import type { ServerStreamMethods, UnaryMethods } from "./proto.gen";

/** An error the bridge returned: a gRPC code's name and a message for people. */
export class BridgeError extends Error {
  constructor(
    public readonly code: string,
    message: string,
    public readonly details: { type: string; value: unknown }[] = [],
  ) {
    super(message);
  }
}

export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

interface Frame {
  id?: number;
  r?: unknown;
  ev?: unknown;
  end?: boolean;
  e?: { code: string; message: string; details?: { type: string; value: unknown }[] };
  push?: string;
  d?: unknown;
}

interface Pending {
  result(v: unknown): void;
  event?(v: unknown): void;
  data?(bytes: Uint8Array): void;
  fail(e: BridgeError): void;
}

/** A running streaming call. */
export interface Stream {
  readonly done: Promise<void>;
  feed(v: unknown): void;
  write(bytes: Uint8Array): void;
  cancel(): void;
}

export interface StreamHandlers<E> {
  event?(e: E): void;
  data?(bytes: Uint8Array): void;
}

type PushHandler = (d: never) => void;

/** The WebSocket to the bridge (internal/gui/bridge, wire.go). */
export class BridgeClient {
  private ws?: WebSocket;
  private next = 1;
  private pending = new Map<number, Pending>();
  private handlers = new Map<string, Set<PushHandler>>();
  private queue: (string | Uint8Array<ArrayBuffer>)[] = [];
  private open = false;

  constructor(private readonly url: string) {}

  /** Runs when the bridge went away and when it is back. */
  onConnection?: (up: boolean) => void;

  connect(): void {
    const ws = new WebSocket(this.url);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onopen = () => {
      this.open = true;
      for (const m of this.queue) ws.send(m);
      this.queue = [];
      this.onConnection?.(true);
    };
    ws.onmessage = (m) => this.receive(m.data as string | ArrayBuffer);
    ws.onclose = () => {
      this.open = false;
      for (const p of this.pending.values()) p.fail(new BridgeError("Unavailable", "the fleet GUI's bridge went away"));
      this.pending.clear();
      this.onConnection?.(false);
      setTimeout(() => this.connect(), 1000);
    };
  }

  on<T>(push: string, fn: (d: T) => void): () => void {
    let set = this.handlers.get(push);
    if (!set) this.handlers.set(push, (set = new Set()));
    set.add(fn as PushHandler);
    return () => set.delete(fn as PushHandler);
  }

  call<T = unknown>(m: string, p: unknown = {}, signal?: AbortSignal): Promise<T> {
    return new Promise<T>((resolve, reject) => {
      signal?.throwIfAborted();
      const id = this.next++;
      const message = JSON.stringify({ id, m, p });
      const abort = () => {
        if (!this.pending.delete(id)) return;
        if (this.open) this.send(JSON.stringify({ id, cancel: true }));
        else this.queue = this.queue.filter((item) => item !== message);
        reject(signal!.reason);
      };
      signal?.addEventListener("abort", abort, { once: true });
      this.pending.set(id, {
        result: (v) => { signal?.removeEventListener("abort", abort); resolve(v as T); },
        fail: (e) => { signal?.removeEventListener("abort", abort); reject(e); },
      });
      this.send(message);
    });
  }

  stream<E>(m: string, p: unknown, h: StreamHandlers<E>): Stream {
    const id = this.next++;
    let cancelled = false;
    const done = new Promise<void>((resolve, reject) => {
      this.pending.set(id, {
        result: () => resolve(),
        event: (v) => !cancelled && h.event?.(v as E),
        data: (b) => !cancelled && h.data?.(b),
        fail: (e) => (cancelled ? resolve() : reject(e)),
      });
    });
    done.catch(() => undefined);
    this.send(JSON.stringify({ id, m, p }));
    return {
      done,
      feed: (v) => this.send(JSON.stringify({ id, in: v })),
      write: (bytes) => {
        const frame = new Uint8Array(4 + bytes.length);
        new DataView(frame.buffer).setUint32(0, id);
        frame.set(bytes, 4);
        this.send(frame);
      },
      cancel: () => {
        if (cancelled) return;
        cancelled = true;
        this.send(JSON.stringify({ id, cancel: true }));
      },
    };
  }

  private send(m: string | Uint8Array<ArrayBuffer>): void {
    if (this.open && this.ws) this.ws.send(m);
    else this.queue.push(m);
  }

  private receive(data: string | ArrayBuffer): void {
    if (typeof data !== "string") {
      const id = new DataView(data).getUint32(0);
      this.pending.get(id)?.data?.(new Uint8Array(data, 4));
      return;
    }
    const f = JSON.parse(data) as Frame;
    if (f.push) {
      for (const fn of this.handlers.get(f.push) ?? []) fn(f.d as never);
      return;
    }
    const p = f.id !== undefined ? this.pending.get(f.id) : undefined;
    if (!p || f.id === undefined) return;
    if (f.e) {
      this.pending.delete(f.id);
      p.fail(new BridgeError(f.e.code, f.e.message, f.e.details));
    } else if (f.end || f.r !== undefined) {
      this.pending.delete(f.id);
      p.result(f.r);
    } else if (f.ev !== undefined) {
      p.event?.(f.ev);
    }
  }
}

let current: BridgeClient | undefined;

export function startBridge(url: string): BridgeClient {
  current = new BridgeClient(url);
  return current;
}

export function bridge(): BridgeClient {
  if (!current) throw new Error("bridge not started");
  return current;
}

/** Partial in, whole out: what a request may leave unset. */
export type DeepPartial<T> = T extends (infer U)[] ? DeepPartial<U>[] : T extends object ? { [K in keyof T]?: DeepPartial<T[K]> } : T;

export interface RpcOptions {
  /** Ask the local daemon, whatever daemon the GUI is on. */
  local?: boolean;
  timeoutMs?: number;
  /** Reject if the bridge has switched daemons or the instance has changed. */
  target?: { gen: number; containerId?: string };
}

/** Calls a unary FleetService RPC. */
export function rpc<M extends keyof UnaryMethods>(method: M, request?: DeepPartial<UnaryMethods[M]["req"]>, { signal, ...opts }: RpcOptions & { signal?: AbortSignal } = {}): Promise<UnaryMethods[M]["res"]> {
  return bridge().call("rpc", { method, request: request ?? {}, ...opts }, signal);
}

/** Runs a server-streaming FleetService RPC. */
export function rpcStream<M extends keyof ServerStreamMethods>(
  method: M,
  request: DeepPartial<ServerStreamMethods[M]["req"]>,
  event: (e: ServerStreamMethods[M]["res"]) => void,
  opts: RpcOptions = {},
): Stream {
  return bridge().stream("rpcStream", { method, request, ...opts }, { event });
}

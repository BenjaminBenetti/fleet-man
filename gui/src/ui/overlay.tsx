import { CheckCircle2, ChevronRight, CircleAlert, Info, TriangleAlert, X } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { FormEvent, MouseEvent as ReactMouseEvent, ReactNode } from "react";
import { createPortal, flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { create } from "zustand";
import { Boundary } from "../dock/Boundary";
import { closeDialog, dismissToast, openDialog, ui, useUI, type Message } from "../store/ui";
import { Button, cx, Field, IconButton, Input, Spinner } from "./basic";
import { beside, trimSeparators, type MenuSide } from "./menuLayout";
import { richTip } from "./tips";

// ---- dialogs -------------------------------------------------------------------

const FOCUSABLE = 'input:not([disabled]),textarea:not([disabled]),select:not([disabled]),button:not([disabled]),[tabindex="0"]';

export interface DialogProps {
  title: ReactNode;
  subtitle?: ReactNode;
  icon?: ReactNode;
  size?: "sm" | "md" | "lg" | "xl";
  /** Without it the dialog has no ×, and neither Escape nor a click beside it closes it: only its own buttons do. */
  onClose?: () => void;
  /** Runs on enter and by the submit button. */
  onSubmit?: () => void;
  onKeyDown?: (e: React.KeyboardEvent<HTMLFormElement>) => void;
  footer?: ReactNode;
  children: ReactNode;
  tone?: "danger";
  className?: string;
  /** Leave the body's padding to the content. */
  flush?: boolean;
  /** Asks for a decision that neither enter nor a click beside it may make. */
  deliberate?: boolean;
  /** A panel shown beside the dialog, such as a terminal of its work. */
  aside?: ReactNode;
}

/** Gives the focus back, unless a panel was opened meanwhile. */
function focusBack(before: HTMLElement | null): () => void {
  const panel = ui().activePanel;
  return () => {
    if (ui().activePanel === panel && before?.isConnected) before.focus();
  };
}

export function Dialog({ title, subtitle, icon, size = "md", onClose, onSubmit, onKeyDown, footer, children, tone, className, flush, deliberate, aside }: DialogProps) {
  const ref = useRef<HTMLFormElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const doc = el.ownerDocument;
    const before = doc.activeElement as HTMLElement | null;
    if (!el.contains(before)) {
      const target = deliberate ? el : (el.querySelector<HTMLElement>("[data-autofocus]") ?? el.querySelector<HTMLElement>(".dialog-body input, .dialog-body textarea") ?? el.querySelector<HTMLElement>(".dialog-foot .btn-primary") ?? el);
      target.focus();
    }
    return focusBack(before);
  }, []);
  const trap = (e: React.KeyboardEvent<HTMLFormElement>) => {
    e.stopPropagation();
    onKeyDown?.(e);
    if (e.key === "Escape") {
      e.preventDefault();
      onClose?.();
    }
    if (e.key === "Tab" && ref.current) {
      const all = [...ref.current.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((x) => x.tabIndex >= 0 && !x.matches(":disabled") && x.offsetParent !== null);
      const first = all[0];
      const last = all[all.length - 1];
      const active = ref.current.ownerDocument.activeElement;
      if (e.shiftKey && (active === first || active === ref.current)) {
        e.preventDefault();
        last?.focus();
      } else if (!e.shiftKey && active === last) {
        e.preventDefault();
        first?.focus();
      }
    }
  };
  const box = (
      <form
        ref={ref}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        className={cx("dialog", `dialog-${size}`, tone === "danger" && "dialog-danger", className)}
        onKeyDown={trap}
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          // Enter does no more than the button would.
          if (!ref.current?.querySelector(".dialog-foot .btn-primary:disabled, .dialog-foot .btn-danger:disabled")) onSubmit?.();
        }}
      >
        <header className="dialog-head">
          {icon && <span className="dialog-icon">{icon}</span>}
          <div className="grow">
            <h2>{title}</h2>
            {subtitle && <p>{subtitle}</p>}
          </div>
          {onClose && <IconButton tip="Close" icon={<X size={16} />} onClick={onClose} tabIndex={-1} />}
        </header>
        <div className={cx("dialog-body", flush && "is-flush")}>{children}</div>
        {footer && <footer className="dialog-foot">{footer}</footer>}
        {/* Enter in a field submits only through a submit button. */}
        {onSubmit && <button type="submit" hidden />}
      </form>
  );
  return (
    <div className="overlay" onMouseDown={(e) => e.target === e.currentTarget && !deliberate && onClose?.()}>
      {aside ? (
        <div className="dialog-pair">
          {box}
          <aside className="dialog-aside">{aside}</aside>
        </div>
      ) : (
        box
      )}
    </div>
  );
}

function Broken({ error, onClose }: { error: Error; onClose: () => void }) {
  return <Dialog title="This dialog broke" size="sm" onClose={onClose} footer={<Button onClick={onClose}>Close</Button>}>{error.message}</Dialog>;
}

/** Renders the open dialogs, each in the window it was opened from. */
export function DialogHost() {
  const dialogs = useUI((s) => s.dialogs);
  return <>{dialogs.map((d) => createPortal(<div key={d.id}><Boundary broken={(e) => <Broken error={e} onClose={() => closeDialog(d.id)} />}>{d.render(() => closeDialog(d.id))}</Boundary></div>, d.doc.defaultView ? d.doc.body : document.body, String(d.id)))}</>;
}

export interface ConfirmOptions {
  title: string;
  body: ReactNode;
  confirm?: string;
  danger?: boolean;
}

export function confirm(o: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    openDialog((close) => {
      const done = (v: boolean) => {
        close();
        resolve(v);
      };
      return (
        <Dialog
          title={o.title}
          size="sm"
          tone={o.danger ? "danger" : undefined}
          icon={o.danger ? <TriangleAlert size={18} /> : undefined}
          onClose={() => done(false)}
          onSubmit={() => done(true)}
          footer={
            <>
              <Button variant="ghost" onClick={() => done(false)}>Cancel</Button>
              <Button variant={o.danger ? "danger" : "primary"} data-autofocus onClick={() => done(true)}>{o.confirm ?? "Confirm"}</Button>
            </>
          }
        >
          <div className="prose">{o.body}</div>
        </Dialog>
      );
    });
  });
}

export interface PromptOptions {
  title: string;
  label?: string;
  hint?: ReactNode;
  value?: string;
  placeholder?: string;
  submit?: string;
  maxLength?: number;
  allowEmpty?: boolean;
  /** What is wrong with a value; "" when nothing is. */
  validate?: (v: string) => string | Promise<string>;
  /** Runs before the dialog closes; a thrown error keeps it open. */
  run?: (v: string) => Promise<unknown>;
}

export function prompt(o: PromptOptions): Promise<string | undefined> {
  return new Promise((resolve) => {
    openDialog((close) => <PromptDialog {...o} done={(v) => (close(), resolve(v))} />);
  });
}

function PromptDialog({ done, ...o }: PromptOptions & { done: (v: string | undefined) => void }) {
  const [value, setValue] = useState(o.value ?? "");
  const [problem, setProblem] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    const v = value.trim();
    if (!v && !o.allowEmpty) return setProblem("Name cannot be empty");
    const p = v ? await o.validate?.(v) : "";
    if (p) return setProblem(p);
    if (!o.run) return done(v);
    setBusy(true);
    try {
      await o.run(v);
      done(v);
    } catch (e) {
      setProblem(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={o.title}
      size="sm"
      onClose={() => done(undefined)}
      onSubmit={() => void submit()}
      footer={
        <>
          <Button variant="ghost" onClick={() => done(undefined)}>Cancel</Button>
          <Button variant="primary" busy={busy} onClick={() => void submit()}>{o.submit ?? "Save"}</Button>
        </>
      }
    >
      <Field label={o.label} hint={o.hint} error={problem}>
        <Input data-autofocus value={value} placeholder={o.placeholder} maxLength={o.maxLength ?? 64} onFocus={(e) => e.target.select()} onValue={(v) => (setValue(v), setProblem(""))} />
      </Field>
    </Dialog>
  );
}

/** Asks the user to pick one of several. */
export function choose<T>(o: { title: string; subtitle?: string; items: { value: T; label: ReactNode; detail?: ReactNode }[] }): Promise<T | undefined> {
  return new Promise((resolve) => {
    openDialog((close) => {
      const done = (v: T | undefined) => {
        close();
        resolve(v);
      };
      return (
        <Dialog title={o.title} subtitle={o.subtitle} size="sm" onClose={() => done(undefined)}>
          <div className="choices">
            {o.items.map((it, i) => (
              <button
                key={i}
                type="button"
                data-autofocus={i === 0 ? "" : undefined}
                onClick={() => done(it.value)}
                onKeyDown={(e) => {
                  const next = e.key === "ArrowDown" ? e.currentTarget.nextElementSibling : e.key === "ArrowUp" ? e.currentTarget.previousElementSibling : null;
                  if (next) (next as HTMLElement).focus();
                }}
              >
                <span>{it.label}</span>
                {it.detail && <small>{it.detail}</small>}
              </button>
            ))}
          </div>
        </Dialog>
      );
    });
  });
}

// ---- menus -----------------------------------------------------------------------

export interface MenuItem {
  label?: ReactNode;
  icon?: ReactNode;
  hint?: string;
  danger?: boolean;
  disabled?: boolean;
  /** Why it is disabled. */
  tip?: string;
  checked?: boolean;
  separator?: boolean;
  heading?: string;
  run?: () => void;
  items?: MenuItem[];
}

interface MenuState {
  open?: { x: number; y: number; items: MenuItem[]; doc: Document; minWidth?: number };
}

const useMenu = create<MenuState>(() => ({}));

/** Opens a menu at the pointer, or under an element. Separators that separate
 * nothing are left out. */
export function openMenu(at: ReactMouseEvent | HTMLElement, items: MenuItem[]): void {
  const usableItems = trimSeparators(items);
  if ("clientX" in at) {
    at.preventDefault();
    at.stopPropagation();
    useMenu.setState({ open: { x: at.clientX, y: at.clientY, items: usableItems, doc: (at.target as HTMLElement).ownerDocument } });
    return;
  }
  const r = at.getBoundingClientRect();
  useMenu.setState({ open: { x: r.left, y: r.bottom + 4, items: usableItems, doc: at.ownerDocument, minWidth: r.width } });
}

export function MenuHost() {
  const open = useMenu((s) => s.open);
  const close = () => useMenu.setState({ open: undefined });
  useEffect(() => {
    if (!open) return;
    const win = open.doc.defaultView;
    win?.addEventListener("blur", close);
    win?.addEventListener("resize", close);
    return () => {
      win?.removeEventListener("blur", close);
      win?.removeEventListener("resize", close);
    };
  }, [open]);
  if (!open) return null;
  return createPortal(
    <div className="menu-layer" onMouseDown={(e) => e.target === e.currentTarget && close()} onContextMenu={(e) => (e.preventDefault(), close())}>
      <MenuList x={open.x} y={open.y} items={open.items} close={close} minWidth={open.minWidth} />
    </div>,
    open.doc.body,
  );
}

/** A submenu: the item it belongs to, the side it prefers, and the way back. */
interface Nested {
  item: { left: number; right: number };
  side: MenuSide;
  /** Opened by the keyboard, which moves into it. */
  keys: boolean;
  enter: () => void;
  back: () => void;
}

function MenuList({ x, y, items, close, minWidth, nested }: { x: number; y: number; items: MenuItem[]; close: () => void; minWidth?: number; nested?: Nested }) {
  const ref = useRef<HTMLDivElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  const [pos, setPos] = useState<{ x: number; y: number; side: MenuSide }>({ x, y, side: nested?.side ?? "right" });
  const [sub, setSub] = useState<{ index: number; left: number; right: number; y: number; keys: boolean }>();
  const aim = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(aim.current), []);
  const openSub = (i: number, el: HTMLElement, keys = false) => {
    clearTimeout(aim.current);
    const r = el.getBoundingClientRect();
    setSub({ index: i, left: r.left, right: r.right, y: r.top - 5, keys });
  };
  // On the way to an open submenu the pointer crosses other items.
  const hover = (fn: () => void) => {
    clearTimeout(aim.current);
    if (sub) aim.current = setTimeout(fn, 140);
    else fn();
  };
  useLayoutEffect(() => {
    const el = ref.current;
    const win = el?.ownerDocument.defaultView;
    if (!el || !win) return;
    const r = el.getBoundingClientRect();
    const at = nested ? beside(nested.item, r.width, win.innerWidth, nested.side) : { x, side: "right" as const };
    setPos({ x: Math.max(6, Math.min(at.x, win.innerWidth - r.width - 6)), y: Math.max(6, Math.min(y, win.innerHeight - r.height - 6)), side: at.side });
    if (nested) {
      if (nested.keys) el.querySelector<HTMLElement>(":scope > button:not([disabled])")?.focus();
      return;
    }
    if (!el.contains(el.ownerDocument.activeElement)) previous.current = el.ownerDocument.activeElement as HTMLElement | null;
    el.focus();
  }, [x, y]);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || nested) return;
    const doc = el.ownerDocument;
    const back = focusBack(previous.current);
    return () => {
      const now = doc.activeElement;
      if (!now || now === doc.body || el.contains(now)) back();
    };
  }, []);
  const move = (e: React.KeyboardEvent) => {
    e.stopPropagation();
    const buttons = [...(ref.current?.querySelectorAll<HTMLElement>(":scope > button:not([disabled])") ?? [])];
    const at = buttons.indexOf(e.currentTarget.ownerDocument.activeElement as HTMLElement);
    if (e.key === "Escape") close();
    else if (e.key === "ArrowDown") buttons[(at + 1) % buttons.length]?.focus();
    else if (e.key === "ArrowUp") buttons[(at - 1 + buttons.length) % buttons.length]?.focus();
    else if (e.key === "ArrowRight" && buttons[at]?.hasAttribute("aria-haspopup")) buttons[at].click();
    else if (e.key === "ArrowLeft" && nested) nested.back();
    else return;
    e.preventDefault();
  };
  return (
    <div ref={ref} tabIndex={-1} className="menu" style={{ left: pos.x, top: pos.y, minWidth }} onKeyDown={move} onMouseEnter={nested?.enter}>
      {items.map((it, i) => {
        if (it.separator) return <div key={i} className="menu-sep" />;
        if (it.heading) return <div key={i} className="menu-heading">{it.heading}</div>;
        return (
          <button
            key={i}
            type="button"
            className={cx("menu-item", it.danger && "is-danger", sub?.index === i && "is-open")}
            disabled={it.disabled}
            data-tip={it.tip}
            data-item={i}
            aria-haspopup={it.items ? "menu" : undefined}
            onMouseEnter={(e) => {
              const el = e.currentTarget;
              if (sub?.index === i) clearTimeout(aim.current);
              else hover(() => (it.items ? openSub(i, el) : setSub(undefined)));
            }}
            onClick={(e) => {
              // A click that no pointer made is the keyboard's.
              if (it.items) return openSub(i, e.currentTarget, e.detail === 0);
              close();
              it.run?.();
            }}
          >
            <span className="menu-icon">{it.checked ? "✓" : it.icon}</span>
            <span className="grow">{it.label}</span>
            {it.hint && <span className="menu-hint">{it.hint}</span>}
            {it.items && <ChevronRight size={14} />}
          </button>
        );
      })}
      {sub && items[sub.index]?.items && (
        <MenuList
          key={`${sub.index}${sub.keys}`}
          x={sub.right + 2}
          y={sub.y}
          items={items[sub.index]!.items!}
          close={close}
          nested={{
            item: sub,
            side: pos.side,
            keys: sub.keys,
            enter: () => clearTimeout(aim.current),
            back: () => {
              ref.current?.querySelector<HTMLElement>(`:scope > [data-item="${sub.index}"]`)?.focus();
              setSub(undefined);
            },
          }}
        />
      )}
    </div>
  );
}

// ---- toasts --------------------------------------------------------------------

const TOAST_ICON = { info: Info, success: CheckCircle2, warning: TriangleAlert, error: CircleAlert };

export function Toaster() {
  const toasts = useUI((s) => s.toasts);
  const doc = useUI((s) => s.activeDoc);
  return createPortal(
    <div className="toasts" role="status">
      {toasts.map((t) => (
        <Toast key={t.id} t={t} />
      ))}
    </div>,
    doc.defaultView ? doc.body : document.body,
  );
}

function Toast({ t }: { t: Message }) {
  const Icon = TOAST_ICON[t.level];
  return (
    <div className={cx("toast", `toast-${t.level}`)}>
      <Icon size={16} />
      <p>{t.text}</p>
      <IconButton size="sm" tip="Dismiss" icon={<X size={13} />} onClick={() => dismissToast(t.id)} />
    </div>
  );
}

// ---- tooltips --------------------------------------------------------------------

/** Shows `data-tip` of whatever the pointer rests on, in every window. */
export function installTooltips(doc: Document): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let tip: HTMLElement | undefined;
  let root: Root | undefined;
  let on: HTMLElement | undefined;
  const hide = () => {
    clearTimeout(timer);
    // Not while React renders.
    const r = root;
    if (r) setTimeout(() => r.unmount());
    tip?.remove();
    tip = root = on = undefined;
  };
  const over = (e: Event) => {
    const target = (e.target as HTMLElement | null)?.closest?.<HTMLElement>("[data-tip]");
    if (target && target === on) return;
    hide();
    const text = target?.dataset["tip"];
    if (!target || !text) return;
    on = target;
    timer = setTimeout(() => {
      if (!target.isConnected) return;
      const win = doc.defaultView;
      if (!win) return;
      tip = doc.createElement("div");
      tip.className = "tooltip";
      const rich = richTip(target);
      if (rich) {
        tip.classList.add("is-rich");
        root = createRoot(tip);
        flushSync(() => root!.render(rich));
      } else tip.textContent = text;
      doc.body.appendChild(tip);
      const r = target.getBoundingClientRect();
      const t = tip.getBoundingClientRect();
      const below = r.bottom + 6 + t.height < win.innerHeight;
      tip.style.top = `${below ? r.bottom + 6 : Math.max(4, r.top - t.height - 6)}px`;
      tip.style.left = `${Math.max(6, Math.min(r.left + r.width / 2 - t.width / 2, win.innerWidth - t.width - 6))}px`;
    }, 450);
  };
  doc.addEventListener("mouseover", over);
  doc.addEventListener("mousedown", hide, true);
  doc.addEventListener("keydown", hide, true);
  doc.addEventListener("mouseleave", hide);
  return () => {
    hide();
    doc.removeEventListener("mouseover", over);
    doc.removeEventListener("mousedown", hide, true);
    doc.removeEventListener("keydown", hide, true);
    doc.removeEventListener("mouseleave", hide);
  };
}

export function Loading({ what }: { what: string }) {
  return (
    <div className="loading">
      <Spinner size={16} /> {what}
    </div>
  );
}

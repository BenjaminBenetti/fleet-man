// Small things the detail views share.
import { useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from "react";
import { useDetail } from "./context";
import { Button, cx } from "../shared/kit";
import { Mark } from "../shared/marks";
import { usePanelDocument } from "../visibility";

/** The colour of a node. Never without its name. */
export const Swatch = ({ id }: { id: string }) => <i className="av-d-swatch" style={{ "--hue": useDetail().hue(id) } as CSSProperties} aria-hidden />;

export function Who({ id, className }: { id: string; className?: string }) {
  const { name } = useDetail();
  return <span className={cx("av-d-who", className)}><Swatch id={id} /><span className="truncate">{name(id)}</span></span>;
}

export function Section({ title, note, actions, children, className }: { title: ReactNode; note?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={cx("av-d-section", className)}>
      <header><h4>{title}</h4>{note && <span className="muted truncate">{note}</span>}<span className="spacer" />{actions}</header>
      {children}
    </section>
  );
}

/** Numbers that matter, each with its name. */
export function Numbers({ of }: { of: ([label: string, value: ReactNode, tone?: "danger" | "warning"] | false | undefined)[] }) {
  return (
    <dl className="av-d-numbers">
      {of.map((n) => n && (
        <div key={n[0]} className={cx(n[2] && `tone-${n[2]} is-toned`)}>
          <dt>{n[0]}</dt>
          <dd>{n[2] && <Mark state={n[2] === "danger" ? "failing" : "unhealthy"} size={11} />}{n[1]}</dd>
        </div>
      ))}
    </dl>
  );
}

/** What there is instead of a list. */
export function Nothing({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return <div className="av-d-nothing"><h4>{title}</h4>{children && <p>{children}</p>}{actions && <div className="row center wrap">{actions}</div>}</div>;
}

export function ReadWarning({ children, retry, busy }: { children: ReactNode; retry?: () => void; busy?: boolean }) {
  return <div className="av-d-log-warning" role="alert">
    <span className="grow selectable">{children}</span>
    {retry && <Button size="sm" busy={busy} onClick={retry}>Try again</Button>}
  </div>;
}

/** Moves between the rows of a list with the arrow keys. */
export function moveFocus(e: React.KeyboardEvent<HTMLElement>, selector: string): boolean {
  const step = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
  if (!step) return false;
  const rows = [...e.currentTarget.querySelectorAll<HTMLElement>(selector)];
  const at = rows.indexOf((e.target as HTMLElement).closest<HTMLElement>(selector)!);
  const next = at < 0 ? rows[0] : rows[at + step];
  if (next) {
    next.focus({ preventScroll: true });
    next.scrollIntoView({ block: "nearest" });
  }
  e.preventDefault();
  return true;
}

/** Rows must not move under the pointer, or while the keyboard is among them:
 * the list stays as it was until the reader leaves it or asks for the new ones. */
export function useHeld<T>(value: T, key = "") {
  const [held, setHeld] = useState<{ value: T; key: string }>(), on = useRef({ pointer: false, focus: false });
  // Do not resurrect an old page when a filter changes and changes back.
  if (held && held.key !== key) setHeld(undefined);
  const set = (what: "pointer" | "focus", is: boolean) => {
    on.current[what] = is;
    const any = on.current.pointer || on.current.focus;
    setHeld((h) => any ? h ?? { value, key } : undefined);
  };
  return {
    value: held?.key === key ? held.value : value,
    /** Takes what has come in since. */
    renew: () => setHeld((h) => h && { value, key }),
    props: {
      onPointerEnter: () => set("pointer", true), onPointerLeave: () => set("pointer", false),
      onFocus: () => set("focus", true), onBlur: (e: React.FocusEvent) => set("focus", e.currentTarget.contains(e.relatedTarget)),
    },
  };
}

/** The browser drops the focus when the element that has it goes away, and with
 * it every key. This hands it to the frame around that element instead. */
export function useKeptFocus(frame: RefObject<HTMLElement | null>) {
  const doc = usePanelDocument();
  // Remember all enclosing frames so the innermost surviving one gets
  // focus, regardless of the order in which their observers run.
  const path = useRef<HTMLElement[]>([]);
  useLayoutEffect(() => {
    const el = frame.current!;
    const Observer = el.ownerDocument.defaultView?.MutationObserver ?? MutationObserver;
    const watch = new Observer(() => {
      if (el.ownerDocument.activeElement !== el.ownerDocument.body) return;
      path.current.find((x) => x.isConnected && !x.closest("[inert]"))?.focus({ preventScroll: true });
    });
    watch.observe(el, { childList: true, subtree: true });
    return () => watch.disconnect();
  }, [frame, doc]);
  return {
    "data-av-focus": "",
    onFocus: (e: React.FocusEvent<HTMLElement>) => {
      const parents: HTMLElement[] = [];
      for (let at: HTMLElement | null = e.target; at; at = at.parentElement) {
        if (at.hasAttribute("data-av-focus")) parents.push(at);
        if (at === frame.current) break;
      }
      path.current = parents;
    },
    onBlur: (e: React.FocusEvent) => { if (e.relatedTarget) path.current = []; },
  };
}

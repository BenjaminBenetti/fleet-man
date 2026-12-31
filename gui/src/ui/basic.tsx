import { Check, ChevronDown, Copy, LoaderCircle, TriangleAlert } from "lucide-react";
import { createContext, forwardRef, useContext, useEffect, useId, useState } from "react";
import type { ButtonHTMLAttributes, CSSProperties, InputHTMLAttributes, ReactNode, SelectHTMLAttributes, TextareaHTMLAttributes } from "react";
import { copyText } from "../api/host";
import type { Tone } from "../lib/instance";
import { notify } from "../store/ui";
import { setRichTip } from "./tips";

export function cx(...names: (string | false | undefined | null)[]): string {
  return names.filter(Boolean).join(" ");
}

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: "default" | "primary" | "soft" | "ghost" | "danger";
  size?: "sm" | "md";
  icon?: ReactNode;
  busy?: boolean;
  tip?: string;
};

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button({ variant = "default", size = "md", icon, busy, tip, className, children, disabled, ...rest }, ref) {
  return (
    <button ref={ref} type="button" data-tip={tip} className={cx("btn", `btn-${variant}`, `btn-${size}`, className)} disabled={disabled || busy} {...rest}>
      {busy ? <Spinner /> : icon}
      {children !== undefined && <span>{children}</span>}
    </button>
  );
});

export const IconButton = forwardRef<HTMLButtonElement, ButtonProps & { active?: boolean }>(function IconButton({ className, icon, children, active, tip, variant = "ghost", size = "md", busy, ...rest }, ref) {
  return (
    <button ref={ref} type="button" aria-label={tip} data-tip={tip} className={cx("icon-btn", `btn-${variant}`, `icon-${size}`, active && "is-active", className)} {...rest}>
      {busy ? <Spinner /> : icon ?? children}
    </button>
  );
});

export function Spinner({ size = 14 }: { size?: number }) {
  return <LoaderCircle className="spin" size={size} aria-hidden />;
}

/** `tip` is shown on hover in place of the plain `title`. */
export function Badge({ tone = "neutral", children, title, tip, className, onClick }: { tone?: Tone; children: ReactNode; title?: string; tip?: ReactNode; className?: string; onClick?: () => void }) {
  return (
    <span ref={(el) => setRichTip(el, tip)} className={cx("badge", `tone-${tone}`, onClick && "is-clickable", className)} data-tip={title} onClick={onClick && ((e) => (e.stopPropagation(), onClick()))}>
      {children}
    </span>
  );
}

export function Dot({ tone, pulse, title }: { tone: Tone; pulse?: boolean; title?: string }) {
  return <span className={cx("dot", `tone-${tone}`, pulse && "pulse")} data-tip={title} />;
}

export function Kbd({ children }: { children: ReactNode }) {
  return <kbd className="kbd">{children}</kbd>;
}

export function Card({ title, icon, actions, children, className, style, onClick }: { title?: ReactNode; icon?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string; style?: CSSProperties; onClick?: () => void }) {
  return (
    <section className={cx("card", onClick && "is-clickable", className)} style={style} onClick={onClick}>
      {title !== undefined && (
        <header className="card-head">
          {icon}
          <h3>{title}</h3>
          <div className="spacer" />
          {actions}
        </header>
      )}
      <div className="card-body">{children}</div>
    </section>
  );
}

export function KeyValue({ rows }: { rows: ([string, ReactNode] | false | undefined)[] }) {
  return (
    <dl className="kv">
      {rows.map((r) => r && (
        <div key={r[0]}>
          <dt>{r[0]}</dt>
          <dd>{r[1]}</dd>
        </div>
      ))}
    </dl>
  );
}

const FieldContext = createContext<{ id: string; invalid: boolean } | undefined>(undefined);

export function Field({ label, hint, error, children, inline, action }: { label?: ReactNode; hint?: ReactNode; error?: string; children: ReactNode; inline?: boolean; action?: ReactNode }) {
  const id = useId();
  return (
    <FieldContext.Provider value={{ id, invalid: !!error }}>
      <div className={cx("field", inline && "field-inline")}>
        {label !== undefined && (
          <div className="field-label">
            <label htmlFor={id}>{label}</label>
            {action}
            {inline && hint && <p className="field-hint">{hint}</p>}
          </div>
        )}
        <div className="field-control">
          {children}
          {error ? <p className="field-error">{error}</p> : !inline && hint && <p className="field-hint">{hint}</p>}
        </div>
      </div>
    </FieldContext.Provider>
  );
}

export const Input = forwardRef<HTMLInputElement, InputHTMLAttributes<HTMLInputElement> & { onValue?: (v: string) => void }>(function Input({ onValue, className, onChange, ...rest }, ref) {
  const f = useContext(FieldContext);
  return (
    <input
      ref={ref}
      id={f?.id}
      className={cx("input", f?.invalid && "is-invalid", className)}
      spellCheck={false}
      autoComplete="off"
      onChange={(e) => {
        onChange?.(e);
        onValue?.(e.target.value);
      }}
      {...rest}
    />
  );
});

export const TextArea = forwardRef<HTMLTextAreaElement, TextareaHTMLAttributes<HTMLTextAreaElement> & { onValue?: (v: string) => void }>(function TextArea({ onValue, className, onChange, ...rest }, ref) {
  const f = useContext(FieldContext);
  return (
    <textarea
      ref={ref}
      id={f?.id}
      className={cx("input textarea", f?.invalid && "is-invalid", className)}
      spellCheck={false}
      onChange={(e) => {
        onChange?.(e);
        onValue?.(e.target.value);
      }}
      {...rest}
    />
  );
});

/** The data- and aria- attributes of an element's props. */
const passOn = (props: object) => Object.fromEntries(Object.entries(props).filter(([k]) => k.startsWith("data-") || k.startsWith("aria-")));

/** A text field that saves when it is left or on enter, and reverts on escape
 * or a failed save. */
export function CommitInput({ value, onCommit, validate, multiline, ...rest }: {
  value: string;
  onCommit: (v: string) => void | Promise<unknown>;
  validate?: (v: string) => string;
  multiline?: boolean;
} & Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "onChange">) {
  const [draft, setDraft] = useState(value);
  const [editing, setEditing] = useState(false);
  const [problem, setProblem] = useState("");
  // A field that is only focused still follows changes made elsewhere.
  useEffect(() => {
    if (!editing) setDraft(value);
  }, [value, editing]);
  const commit = async () => {
    setEditing(false);
    if (!editing || draft === value) return setProblem("");
    const p = validate?.(draft) ?? "";
    setProblem(p);
    if (p) return;
    try {
      await onCommit(draft);
    } catch (e) {
      setDraft(value);
      notify("error", e instanceof Error ? e.message : String(e));
    }
  };
  const props = {
    value: draft,
    onBlur: () => void commit(),
    onValue: (v: string) => {
      setEditing(true);
      setDraft(v);
      if (problem) setProblem(validate?.(v) ?? "");
    },
    onKeyDown: (e: React.KeyboardEvent<HTMLElement>) => {
      if (e.key === "Enter" && (!multiline || e.ctrlKey || e.metaKey)) {
        e.preventDefault();
        e.currentTarget.blur();
      }
      if (e.key === "Escape") {
        e.stopPropagation();
        setDraft(value);
        setProblem("");
        setEditing(false);
        const el = e.currentTarget;
        setTimeout(() => el.blur());
      }
    },
  };
  return (
    <>
      {multiline ? <TextArea {...props} {...passOn(rest)} rows={5} placeholder={rest.placeholder} disabled={rest.disabled} /> : <Input {...rest} {...props} />}
      {problem && <p className="field-error">{problem}</p>}
    </>
  );
}

export interface Option<V extends string = string> {
  value: V;
  label: string;
  disabled?: boolean;
  group?: string;
}

export function Select<V extends string>({ value, options, onValue, className, ...rest }: { value: V; options: Option<V>[]; onValue: (v: V) => void; className?: string } & Omit<SelectHTMLAttributes<HTMLSelectElement>, "value" | "onChange">) {
  const f = useContext(FieldContext);
  const groups = [...new Set(options.map((o) => o.group))];
  const render = (o: Option<V>) => (
    <option key={o.value} value={o.value} disabled={o.disabled}>
      {o.label}
    </option>
  );
  return (
    <span className={cx("select", className)}>
      <select id={f?.id} value={value} onChange={(e) => onValue(e.target.value as V)} {...rest}>
        {groups.map((g) => (g ? <optgroup key={g} label={g}>{options.filter((o) => o.group === g).map(render)}</optgroup> : options.filter((o) => !o.group).map(render)))}
      </select>
      <ChevronDown size={14} aria-hidden />
    </span>
  );
}

export function Toggle({ checked, onChange, disabled, label }: { checked: boolean; onChange: (v: boolean) => void; disabled?: boolean; label?: string }) {
  const f = useContext(FieldContext);
  return (
    <button id={f?.id} type="button" role="switch" aria-checked={checked} aria-label={label} disabled={disabled} className={cx("toggle", checked && "is-on")} onClick={() => onChange(!checked)}>
      <span />
    </button>
  );
}

export function CheckBox({ checked, onChange, children, disabled }: { checked: boolean; onChange: (v: boolean) => void; children?: ReactNode; disabled?: boolean }) {
  return (
    <button type="button" role="checkbox" aria-checked={checked} disabled={disabled} className={cx("checkbox", checked && "is-on")} onClick={() => onChange(!checked)}>
      <span className="box">{checked && <Check size={12} strokeWidth={3} />}</span>
      {children}
    </button>
  );
}

/** Button-based radio groups have a single tab stop, like native radios. */
export function radioKeys(e: React.KeyboardEvent<HTMLElement>) {
  if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  const step = e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : e.key === "ArrowRight" || e.key === "ArrowDown" ? 1 : 0;
  if (!step) return;
  const buttons = [...e.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="radio"]:enabled')];
  const at = buttons.indexOf(e.currentTarget.ownerDocument.activeElement as HTMLButtonElement);
  if (at < 0 || buttons.length < 2) return;
  e.preventDefault();
  const next = buttons[(at + step + buttons.length) % buttons.length]!;
  next.focus();
  next.click();
}

export function Segmented<V extends string>({ value, options, onChange, disabled, label }: { value: V; options: { value: V; label: ReactNode; tip?: string; disabled?: boolean }[]; onChange: (v: V) => void; disabled?: boolean; label?: string }) {
  const focus = options.find((o) => o.value === value && !o.disabled) ?? options.find((o) => !o.disabled);
  return (
    <div className="segmented" role="radiogroup" aria-label={label} onKeyDown={radioKeys}>
      {options.map((o) => (
        <button key={o.value} type="button" role="radio" tabIndex={o === focus ? 0 : -1} aria-checked={o.value === value} data-tip={o.tip} disabled={disabled || o.disabled} className={cx(o.value === value && "is-on")} onClick={() => onChange(o.value)}>
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Empty({ icon, title, children, actions }: { icon?: ReactNode; title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="empty">
      {icon && <div className="empty-icon">{icon}</div>}
      <h3>{title}</h3>
      {children && <p>{children}</p>}
      {actions && <div className="row center">{actions}</div>}
    </div>
  );
}

export function Callout({ tone = "info", title, children }: { tone?: Tone; title?: ReactNode; children?: ReactNode }) {
  return (
    <div className={cx("callout", `tone-${tone}`)}>
      <TriangleAlert size={16} aria-hidden />
      <div>
        {title && <strong>{title}</strong>}
        {children && <div>{children}</div>}
      </div>
    </div>
  );
}

/** A value with a button that copies it. */
export function Copyable({ text, what, mono = true }: { text: string; what: string; mono?: boolean }) {
  return (
    <span className={cx("copyable", mono && "mono")}>
      <span data-tip={text}>{text}</span>
      <IconButton size="sm" tip={`Copy ${what}`} icon={<Copy size={13} />} onClick={() => void copyText(text).then(() => notify("success", `${what} copied to clipboard`))} />
    </span>
  );
}

export function Collapse({ title, count, open, onToggle, children, actions }: { title: ReactNode; count?: number; open: boolean; onToggle: () => void; children: ReactNode; actions?: ReactNode }) {
  return (
    <div className={cx("collapse", open && "is-open")}>
      <div className="collapse-head">
        <button type="button" onClick={onToggle} aria-expanded={open}>
          <ChevronDown size={14} />
          <span>{title}</span>
          {count !== undefined && <span className="muted">{count}</span>}
        </button>
        <div className="spacer" />
        {actions}
      </div>
      {open && <div className="collapse-body">{children}</div>}
    </div>
  );
}

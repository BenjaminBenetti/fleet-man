import { Search } from "lucide-react";
import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { Command } from "../commands";
import { everything, suggestions, type Section } from "../everything";
import { search } from "../lib/search";
import { useUI } from "../store/ui";
import { cx, Kbd } from "./basic";
import { create } from "zustand";

type Mode = "commands" | "go";
const usePalette = create<{ mode: Mode }>(() => ({ mode: "commands" }));

export function openPalette(mode: Mode): void {
  usePalette.setState({ mode });
  useUI.setState({ palette: true });
}

let recent: string[] = [];

export function Palette() {
  const open = useUI((s) => s.palette);
  if (!open) return null;
  return <PaletteBody />;
}

function PaletteBody() {
  const mode = usePalette((s) => s.mode);
  const doc = useUI((s) => s.activeDoc);
  const [q, setQ] = useState("");
  const [at, setAt] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  const before = useRef<Element | null>(doc.activeElement);
  const items = useMemo(() => everything(mode === "go"), [mode]);
  const sections = useMemo((): Section[] => {
    if (q.trim()) return [{ title: "", items: search(items, q, 100) }];
    const last = recent.flatMap((id) => items.find((c) => c.id === id) ?? []);
    const rest = suggestions(mode === "go").map((s) => ({ ...s, items: s.items.filter((c) => !last.some((l) => l.id === c.id)) }));
    return [{ title: "Recent", items: last }, ...rest].filter((s) => s.items.length > 0);
  }, [q, items, mode]);
  const found = useMemo(() => sections.flatMap((s) => s.items), [sections]);
  const close = () => {
    useUI.setState({ palette: false });
    (before.current as HTMLElement | null)?.focus?.();
  };
  const pick = (c: Command | undefined) => {
    if (!c) return;
    close();
    recent = [c.id, ...recent.filter((id) => id !== c.id)].slice(0, 5);
    c.run();
  };
  useEffect(() => setAt(0), [q]);
  useEffect(() => {
    const el = list.current?.querySelector(`[data-at="${at}"]`);
    if (at === 0) list.current?.scrollTo(0, 0);
    else el?.scrollIntoView({ block: "nearest" });
  }, [at, sections]);
  return createPortal(
    <div className="overlay palette-overlay" onMouseDown={(e) => e.target === e.currentTarget && close()}>
      <div
        className="palette"
        onKeyDown={(e) => {
          e.stopPropagation();
          if (e.key === "Escape") close();
          else if (e.key === "ArrowDown") setAt(Math.min(found.length - 1, at + 1));
          else if (e.key === "ArrowUp") setAt(Math.max(0, at - 1));
          else if (e.key === "PageDown") setAt(Math.min(found.length - 1, at + 10));
          else if (e.key === "PageUp") setAt(Math.max(0, at - 10));
          else if (e.key === "Enter") pick(found[at]);
          else return;
          e.preventDefault();
        }}
      >
        <div className="palette-input">
          <Search size={16} />
          <input autoFocus spellCheck={false} placeholder={mode === "go" ? "Go to an instance or session, or do anything…" : "Search every fleet, instance and action…"} value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        <div className="palette-list" ref={list} role="listbox">
          {sections.map((s, n) => (
            <Fragment key={n}>
              {s.title && <div className="palette-heading" role="presentation">{s.title}</div>}
              {s.items.map((c) => {
                const i = found.indexOf(c);
                return (
                  <button key={c.id} type="button" role="option" data-at={i} aria-selected={i === at} className={cx(i === at && "is-on", c.danger && "is-danger")} onMouseMove={() => i !== at && setAt(i)} onClick={() => pick(c)}>
                    <span className="palette-icon">{c.icon}</span>
                    <span className="truncate">{c.title}</span>
                    <span className="faint">{c.group}</span>
                    <span className="spacer" />
                    {c.keys && <Kbd>{c.keys}</Kbd>}
                  </button>
                );
              })}
            </Fragment>
          ))}
          {found.length === 0 && <p className="tree-note">Nothing matches.</p>}
        </div>
      </div>
    </div>,
    doc.defaultView ? doc.body : document.body,
  );
}

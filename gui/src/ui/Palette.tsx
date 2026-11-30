import { Search } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { commands, destinations, type Command } from "../commands";
import { useUI } from "../store/ui";
import { cx, Kbd } from "./basic";
import { create } from "zustand";

type Mode = "commands" | "go";
const usePalette = create<{ mode: Mode }>(() => ({ mode: "commands" }));

export function openPalette(mode: Mode): void {
  usePalette.setState({ mode });
  useUI.setState({ palette: true });
}

const recent: string[] = [];

/** How well a text matches: every word in it, the earlier the better. */
function score(c: Command, words: string[]): number {
  const title = c.title.toLowerCase();
  const all = `${title} ${c.group.toLowerCase()} ${(c.words ?? "").toLowerCase()}`;
  let s = 0;
  for (const w of words) {
    const at = title.indexOf(w);
    if (at === 0) s += 6;
    else if (at > 0) s += /\W/.test(title[at - 1]!) ? 4 : 2;
    else if (all.includes(w)) s += 1;
    else return -1;
  }
  return s;
}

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
  const items = useMemo(() => (mode === "go" ? [...destinations(), ...commands()] : [...commands(), ...destinations()]), [mode]);
  const found = useMemo(() => {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean);
    if (!words.length) {
      const last = recent.flatMap((id) => items.find((c) => c.id === id) ?? []);
      return [...new Set([...last, ...items.filter((c) => !c.id.startsWith("theme."))])].slice(0, 80);
    }
    return items
      .map((c, i) => ({ c, s: score(c, words), i }))
      .filter((x) => x.s >= 0)
      .sort((a, b) => b.s - a.s || a.i - b.i)
      .slice(0, 60)
      .map((x) => x.c);
  }, [q, items]);
  const close = () => {
    useUI.setState({ palette: false });
    (before.current as HTMLElement | null)?.focus?.();
  };
  const pick = (c: Command | undefined) => {
    if (!c) return;
    close();
    recent.unshift(c.id);
    recent.splice(6);
    c.run();
  };
  useEffect(() => setAt(0), [q]);
  useEffect(() => {
    list.current?.children[at]?.scrollIntoView({ block: "nearest" });
  }, [at]);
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
          <input autoFocus spellCheck={false} placeholder={mode === "go" ? "Go to an instance or session…" : "Do anything…"} value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        <div className="palette-list" ref={list} role="listbox">
          {found.map((c, i) => (
            <button key={c.id} type="button" role="option" aria-selected={i === at} className={cx(i === at && "is-on")} onMouseMove={() => i !== at && setAt(i)} onClick={() => pick(c)}>
              <span className="palette-icon">{c.icon}</span>
              <span className="truncate">{c.title}</span>
              <span className="faint">{c.group}</span>
              <span className="spacer" />
              {c.keys && <Kbd>{c.keys}</Kbd>}
            </button>
          ))}
          {found.length === 0 && <p className="tree-note">Nothing matches.</p>}
        </div>
      </div>
    </div>,
    doc.defaultView ? doc.body : document.body,
  );
}

import { Check, Copy, Download, Pencil, Plus, Search, Trash2, Upload } from "lucide-react";
import { useMemo, useState } from "react";
import { host } from "../api/host";
import { errorText } from "../api/client";
import { notify, openDialog, setPrefs, ui, usePref } from "../store/ui";
import { allThemes, findTheme, resolved, useCurrentThemeId } from "../theme/current";
import { COLOR_KEYS, type ColorKey, type ThemeSpec } from "../theme/types";
import { Button, cx, Field, IconButton, Input, Segmented, Select, Toggle } from "../ui/basic";
import { Dialog, openMenu } from "../ui/overlay";

export function pickTheme(): void {
  openDialog((close) => (
    <Dialog title="Appearance" subtitle="Choose a color theme" size="xl" onClose={close} footer={<ThemeFooter close={close} />}>
      <ThemeGallery />
    </Dialog>
  ));
}

function ThemeFooter({ close }: { close: () => void }) {
  return (
    <>
      <span className="muted row"><Check size={14} /> Saved on this device</span>
      <span className="spacer" />
      <Button onClick={() => void importTheme()} icon={<Upload size={14} />}>Import…</Button>
      <Button onClick={() => editTheme(undefined)} icon={<Plus size={14} />}>New theme</Button>
      <Button variant="primary" data-autofocus onClick={close}>Done</Button>
    </>
  );
}

/** A small picture of the app in a theme. */
export function ThemePreview({ spec }: { spec: ThemeSpec }) {
  const css = resolved(spec).css;
  const v = (k: string) => css[k] ?? "";
  return (
    <svg className="theme-preview" viewBox="0 0 200 116" preserveAspectRatio="xMidYMid slice" aria-hidden>
      <rect width="200" height="116" fill={v("bg")} />
      <rect width="54" height="116" fill={v("panel")} />
      <circle cx="14" cy="15" r="5" fill={v("accent")} />
      <rect x="24" y="12.5" width="22" height="5" rx="2.5" fill={v("text")} opacity=".75" />
      <rect x="8" y="30" width="38" height="11" rx="4" fill={v("accent-soft")} />
      {[34, 50, 64, 78].map((y, i) => (
        <g key={y}>
          <circle cx="15" cy={y + 1.5} r="2.4" fill={[v("accent-text"), v("success"), v("warning"), v("muted")][i]} />
          <rect x="22" y={y} width={[18, 20, 14, 17][i]} height="3" rx="1.5" fill={v("muted")} opacity=".8" />
        </g>
      ))}
      <rect x="64" y="12" width="48" height="6" rx="3" fill={v("text")} opacity=".85" />
      <rect x="64" y="23" width="80" height="3.5" rx="1.75" fill={v("muted")} opacity=".7" />
      <rect x="64" y="34" width="126" height="38" rx="6" fill={v("term-bg")} stroke={v("border-soft")} />
      {[
        [72, 43, 12, "green"], [87, 43, 30, "muted"], [72, 51, 22, "blue"], [97, 51, 40, "text"], [72, 59, 16, "purple"], [91, 59, 24, "yellow"], [118, 59, 18, "pink"],
      ].map(([x, y, w, c]) => (
        <rect key={`${x}${y}`} x={x as number} y={y as number} width={w as number} height="3" rx="1.5" fill={c === "muted" || c === "text" ? v(c) : v(`c-${c}`)} />
      ))}
      {[64, 108, 152].map((x, i) => (
        <g key={x}>
          <rect x={x} y="80" width="38" height="24" rx="6" fill={v("card")} stroke={v("border-soft")} />
          <rect x={x + 7} y="88" width="16" height="3" rx="1.5" fill={v("muted")} />
          <rect x={x + 7} y="94" width={[22, 14, 18][i]} height="4" rx="2" fill={[v("accent"), v("success"), v("danger")][i]} />
        </g>
      ))}
    </svg>
  );
}

type Show = "all" | "dark" | "light";

export function ThemeGallery() {
  const customThemes = usePref("customThemes");
  const follow = usePref("followSystem");
  const light = usePref("lightTheme");
  const dark = usePref("darkTheme");
  const current = useCurrentThemeId();
  const [q, setQ] = useState("");
  const [show, setShow] = useState<Show>("all");
  const themes = useMemo(() => {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean);
    return allThemes().filter((t) => (show === "all" || t.dark === (show === "dark")) && words.every((w) => `${t.name} ${t.family} ${t.description} ${t.dark ? "dark" : "light"}`.toLowerCase().includes(w)));
  }, [q, show, customThemes]);
  const pick = (t: ThemeSpec) => {
    if (follow) setPrefs(t.dark ? { darkTheme: t.id } : { lightTheme: t.id });
    else setPrefs({ theme: t.id });
  };
  const selected = (t: ThemeSpec) => (follow ? t.id === light || t.id === dark : t.id === current);
  return (
    <>
      <div className="row wrap theme-tools">
        <span className="search-box">
          <Search size={14} />
          <Input placeholder={`Search ${allThemes().length} themes`} value={q} onValue={setQ} />
        </span>
        <Segmented<Show> value={show} onChange={setShow} options={[{ value: "all", label: "All" }, { value: "dark", label: "Dark" }, { value: "light", label: "Light" }]} />
        <span className="spacer" />
        <label className="row">
          <span className="muted">Match the system</span>
          <Toggle checked={follow} onChange={(v) => setPrefs({ followSystem: v })} label="Match the system" />
        </label>
      </div>
      {follow && <p className="muted">Pick one dark and one light theme: the desktop's mode decides between them.</p>}
      <div className="theme-grid" role="radiogroup">
        {themes.map((t) => (
          <div
            key={t.id}
            role="radio"
            aria-checked={selected(t)}
            tabIndex={0}
            className={cx("theme-card", selected(t) && "is-on")}
            onClick={() => pick(t)}
            onKeyDown={(e) => {
              if (e.key !== "Enter" && e.key !== " ") return;
              e.preventDefault();
              e.stopPropagation();
              pick(t);
            }}
            onContextMenu={(e) =>
              openMenu(e, [
                { label: "Use", run: () => pick(t) },
                { label: "Make a copy…", icon: <Copy size={14} />, run: () => editTheme(t, true) },
                { label: "Export…", icon: <Download size={14} />, run: () => void exportTheme(t) },
                ...(t.custom
                  ? [
                      { separator: true },
                      { label: "Edit…", icon: <Pencil size={14} />, run: () => editTheme(t) },
                      { label: "Delete", icon: <Trash2 size={14} />, danger: true, run: () => setPrefs({ customThemes: ui().prefs.customThemes.filter((x) => x.id !== t.id) }) },
                    ]
                  : []),
              ])
            }
          >
            <ThemePreview spec={t} />
            <div className="theme-name">
              <b>{t.name}</b>
              {selected(t) && <span className="theme-check"><Check size={12} strokeWidth={3} /></span>}
              <span className="spacer" />
              <IconButton size="sm" tip={t.custom ? "Edit" : "Customize a copy"} icon={<Pencil size={12} />} onClick={(e) => (e.stopPropagation(), editTheme(t, !t.custom))} />
            </div>
            <small className="muted">{t.description}</small>
          </div>
        ))}
      </div>
    </>
  );
}

function editTheme(t: ThemeSpec | undefined, copy = false): void {
  openDialog((close) => <ThemeEditor base={t ?? findTheme(ui().prefs.theme) ?? allThemes()[0]!} copy={copy || !t} onClose={close} />);
}

const LABELS: Record<ColorKey, string> = {
  bg: "Canvas", panel: "Sidebar", card: "Cards", border: "Borders", fg: "Text", muted: "Quiet text", accent: "Accent", red: "Red", orange: "Orange", yellow: "Yellow", green: "Green", cyan: "Cyan", blue: "Blue", purple: "Purple", pink: "Pink",
};

function ThemeEditor({ base, copy, onClose }: { base: ThemeSpec; copy: boolean; onClose: () => void }) {
  const [before] = useState(ui().prefs.theme);
  const [t, setT] = useState<ThemeSpec>(() => (copy ? { ...base, id: `custom-${Date.now().toString(36)}`, name: `${base.name} copy`, custom: true, ansi: undefined, termBg: undefined, termFg: undefined, cursor: undefined, selection: undefined, accentFg: undefined } : base));
  const save = () => {
    setPrefs({ customThemes: [...ui().prefs.customThemes.filter((x) => x.id !== t.id), { ...t, custom: true }], theme: t.id, followSystem: false });
    notify("success", `Saved theme ${t.name}`);
    onClose();
  };
  const cancel = () => {
    setPrefs({ theme: before });
    onClose();
  };
  return (
    <Dialog
      title={copy ? "New theme" : "Edit theme"}
      size="lg"
      onClose={cancel}
      onSubmit={save}
      footer={
        <>
          <Button icon={<Download size={14} />} onClick={() => void exportTheme(t)}>Export…</Button>
          <span className="spacer" />
          <Button variant="ghost" onClick={cancel}>Cancel</Button>
          <Button variant="primary" onClick={save}>Save and use</Button>
        </>
      }
    >
      <div className="theme-editor">
        <div className="col">
          <Field label="Name">
            <Input maxLength={40} value={t.name} onValue={(name) => setT({ ...t, name })} />
          </Field>
          <Field label="Description">
            <Input maxLength={60} value={t.description} onValue={(description) => setT({ ...t, description })} />
          </Field>
          <Field label="Kind">
            <Select value={t.dark ? "dark" : "light"} options={[{ value: "dark", label: "Dark" }, { value: "light", label: "Light" }]} onValue={(v) => setT({ ...t, dark: v === "dark" })} />
          </Field>
          <ThemePreview spec={t} />
        </div>
        <div className="color-grid">
          {COLOR_KEYS.map((k) => (
            <label key={k} className="color-row">
              <input type="color" value={t[k]} onChange={(e) => setT({ ...t, [k]: e.target.value })} />
              <span className="grow">{LABELS[k]}</span>
              <Input className="mono" maxLength={7} value={t[k]} onValue={(v) => /^#[0-9a-fA-F]{6}$/.test(v) && setT({ ...t, [k]: v })} />
            </label>
          ))}
        </div>
      </div>
    </Dialog>
  );
}

async function exportTheme(t: ThemeSpec): Promise<void> {
  const { custom: _c, ...spec } = t;
  const path = await host.saveText(`${t.name.toLowerCase().replace(/[^a-z0-9]+/g, "-")}.fleet-theme.json`, JSON.stringify(spec, null, 2));
  if (path) notify("success", `Saved ${path}`);
}

async function importTheme(): Promise<void> {
  const f = await host.openText();
  if (!f) return;
  try {
    const t = parseTheme(f.text);
    setPrefs({ customThemes: [...ui().prefs.customThemes.filter((x) => x.id !== t.id), t], theme: t.id, followSystem: false });
    notify("success", `Imported theme ${t.name}`);
  } catch (e) {
    notify("error", `Could not import ${f.path}: ${errorText(e)}`);
  }
}

export function parseTheme(text: string): ThemeSpec {
  const raw = JSON.parse(text) as Partial<ThemeSpec>;
  if (typeof raw.name !== "string" || !raw.name) throw new Error("the theme has no name");
  for (const k of COLOR_KEYS) if (!/^#[0-9a-fA-F]{6}$/.test(String(raw[k]))) throw new Error(`"${k}" is not a #rrggbb color`);
  if (raw.ansi && (!Array.isArray(raw.ansi) || raw.ansi.length !== 16)) throw new Error('"ansi" needs 16 colors');
  const id = `custom-${raw.name.toLowerCase().replace(/[^a-z0-9]+/g, "-")}`;
  return { ...(raw as ThemeSpec), id, dark: !!raw.dark, description: raw.description ?? "", family: raw.family ?? "Custom", custom: true };
}

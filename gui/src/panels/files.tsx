import {
  ArrowDown, ArrowLeft, ArrowRight, ArrowUp, ArrowUpDown, Check, ChevronLeft, ChevronRight, ClipboardPaste, Copy, Download,
  Ellipsis, Eye, EyeOff, FolderOpen, FolderPlus, House, LayoutGrid, List, Play, RefreshCw, Search, Upload, X,
} from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { DragEvent, KeyboardEvent, MouseEvent } from "react";
import type { IDockviewPanelProps } from "dockview-react";
import { copyFiles, pasteFiles, sourceOf, stage, transfer, type Operation, type Progress } from "../actions/files";
import { startInstance } from "../actions/instances";
import { bridge, errorText, type Stream } from "../api/client";
import { copyText, host, mac, pathOf } from "../api/host";
import { findPanel, type PanelParams } from "../dock/dock";
import { openFilePreview } from "../dock/open";
import { Previews } from "../lib/filePreviews";
import { basename, breadcrumbs, compactFiles, inside, listed, nameParts, parentOf, selectFiles, typeLabel, workspacePath, type Directory, type FileEntry, type FileTarget, type SortBy } from "../lib/files";
import { bytes, isRunning, isStopped, parseRef, refKey, STATUS } from "../lib/instance";
import { useData, useInstance } from "../store/data";
import { notify, useActiveKey, useUI } from "../store/ui";
import { Button, cx, Dot, Empty, IconButton, Input, Spinner } from "../ui/basic";
import { hasFiles } from "../ui/dnd";
import { Loading, openMenu, prompt, type MenuItem } from "../ui/overlay";
import { FilePreview, MainPreview, Thumbnail } from "./filePreview";
import { FileItems, type FileItemsHandle } from "./fileItems";
import { prepareOnDrag, trackDrag, type FileDrag } from "./fileDrag";

const modifier = mac ? "⌘" : "Ctrl+";
const dates = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const sorts: [SortBy, string][] = [["name", "Name"], ["size", "Size"], ["time", "Modified"]];
type Job = { text: string; stream?: Stream };

export function FilesPanel({ api, params }: IDockviewPanelProps<PanelParams["files"]>) {
  const active = useActiveKey();
  const gen = useData((s) => s.conn?.gen);
  const ref = useMemo(() => active ? parseRef(active) : undefined, [active]);
  const instance = useInstance(ref);
  const containerId = instance?.containerId;
  const target = useMemo(() => ref && gen !== undefined ? { ...ref, gen, containerId } : undefined, [ref, gen, containerId]);
  const [compact, setCompact] = useState(() => compactFiles(api.width));
  useLayoutEffect(() => {
    const resize = ({ width }: { width: number }) => { if (width) setCompact(compactFiles(width)); };
    resize(api);
    const listener = api.onDidDimensionsChange(resize);
    return () => listener.dispose();
  }, [api]);
  // Keep the user's choice when moving between a sidebar and the main area.
  const [views, setViews] = useState({ narrow: true, wide: false });
  const mode = compact ? "narrow" : "wide";
  useEffect(() => api.setTitle(compact ? "Files" : "File browser"), [api, compact]);
  // Consume the request once. Restoring the layout must never reopen a file.
  const preview = params.preview;
  useEffect(() => {
    if (preview) api.updateParameters({ preview: undefined });
  }, [api, preview]);
  if (!instance || !target || !isRunning(instance)) return (
    <div className="files">
      <Empty icon={<FolderOpen size={22} />} title={instance ? active + " is " + STATUS[instance.status].word : "No active instance"}
        actions={target && isStopped(instance) && <Button icon={<Play size={14} />} onClick={() => void startInstance(target)}>Start instance</Button>}>
        {instance ? "Files are available when the instance is running." : "Select an instance in the explorer to browse its files."}
      </Empty>
    </div>
  );
  return <Browser key={[gen, active, instance.containerId].join("|")} target={target} compact={compact}
    requested={preview?.key === active && workspacePath(preview.path) ? preview.path : undefined}
    list={views[mode]} setList={(list) => setViews({ ...views, [mode]: list })} />;
}

function Browser({ target, compact, list, setList, requested }: { target: FileTarget; compact: boolean; list: boolean; setList: (list: boolean) => void; requested?: string }) {
  const panel = useRef<HTMLDivElement>(null);
  const active = useUI((s) => s.activePanel === "files");
  const body = useRef<HTMLDivElement>(null);
  const items = useRef<FileItemsHandle>(null);
  const filterInput = useRef<HTMLInputElement>(null);
  const [folder, setFolder] = useState<Directory>();
  const [loading, setLoading] = useState(true);
  const [problem, setProblem] = useState("");
  const [editing, setEditing] = useState(false);
  const [back, setBack] = useState<string[]>([]);
  const [forward, setForward] = useState<string[]>([]);
  const [filter, setFilter] = useState("");
  const [hidden, setHidden] = useState(false);
  const [sort, setSort] = useState<SortBy>("name");
  const [desc, setDesc] = useState(false);
  const [selected, setSelected] = useState<string[]>([]);
  const [cursor, setCursor] = useState("");
  const [preview, setPreview] = useState("");
  const scroll = useRef(0);
  const anchor = useRef("");
  const request = useRef(0);
  const [over, setOver] = useState("");
  const [job, setJob] = useState<Job>();
  const [preparing, setPreparing] = useState<Job>();
  const status = job ?? preparing;
  const running = useRef({ prepare: false, transfer: false });
  const pointer = useRef<number>(undefined);
  const fileDrag = useRef<FileDrag>(undefined);
  const dir = folder?.dir ?? "";
  const entries = useMemo(() => listed(folder?.entries ?? [], filter, hidden, sort, desc), [folder, filter, hidden, sort, desc]);
  const shown = preview ? folder?.entries.find((f) => f.name === preview) : undefined;
  const inline = !!shown && !compact;
  const previews = useMemo(() => new Previews(target, dir), [target, folder]);
  const markedNames = useMemo(() => new Set(selected), [selected]);
  const chosen = useMemo(() => {
    return entries.filter((f) => markedNames.has(f.name));
  }, [entries, markedNames]);
  const selectedIndex = chosen[0] ? entries.indexOf(chosen[0]) : -1;
  const paths = (files: FileEntry[]) => files.map((f) => inside(dir, f.name));
  const focus = () => panel.current?.focus({ preventScroll: true });

  async function visit(path: string, direction?: "back" | "forward", file?: string) {
    const id = ++request.current;
    setLoading(true);
    setEditing(false);
    setProblem("");
    try {
      const read = (dir: string) => bridge().call<Directory>("files.list", { ...target, dir });
      let next = await read(path);
      if (id !== request.current) return;
      if (file?.includes("/")) next = await read(inside(next.workspace, parentOf(file)));
      if (id !== request.current) return;
      if (dir !== next.dir) {
        if (dir) {
          setBack(direction === "back" ? back.slice(0, -1) : [...back, dir]);
          setForward(direction === "forward" ? forward.slice(0, -1) : direction === "back" ? [...forward, dir] : []);
        }
        setSelected([]);
        setCursor("");
        anchor.current = "";
        scroll.current = 0;
        setPreview("");
        setFilter("");
        if (body.current) body.current.scrollTop = 0;
      }
      setFolder(next);
      if (file) {
        const name = basename(file);
        if (next.entries.some((f) => f.name === name && f.kind === "file")) {
          setSelected([name]);
          setCursor(name);
          setPreview(name);
        } else setProblem(`Could not find ${name}.`);
      }
      if (next.skipped) setProblem("Skipped " + next.skipped + (next.skipped === 1 ? " name" : " names") + " that can't be displayed as UTF-8.");
    } catch (e) {
      if (id === request.current) setProblem(errorText(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }

  useEffect(() => {
    if (!requested) void visit("");
    return () => {
      request.current++;
      fileDrag.current?.cancel();
    };
  }, []);

  useEffect(() => {
    if (requested) void visit("", undefined, requested);
  }, [requested]);

  useLayoutEffect(() => {
    if (!inline && body.current) body.current.scrollTop = scroll.current;
  }, [inline]);

  useLayoutEffect(() => {
    items.current?.reveal(selectedIndex);
  }, [list, compact, preview, folder]);

  useLayoutEffect(() => {
    items.current?.reveal(!filter && selectedIndex >= 0 ? selectedIndex : 0);
  }, [filter]);

  useEffect(() => {
    const el = panel.current;
    if (!active || !el) return;
    const timer = setTimeout(() => {
      if (!el.contains(el.ownerDocument.activeElement)) focus();
    }, 0);
    return () => clearTimeout(timer);
  }, [active, !!folder]);

  useLayoutEffect(() => {
    const address = panel.current?.querySelector(".file-address.row");
    if (!address) return;
    const observer = new ResizeObserver(() => { address.scrollLeft = address.scrollWidth; });
    observer.observe(address);
    return () => observer.disconnect();
  }, [dir, editing]);

  function pick(file: FileEntry, e?: { shiftKey: boolean; ctrlKey: boolean; metaKey: boolean }) {
    setSelected(selectFiles(entries, selected, file.name, anchor.current, !!e?.shiftKey, !!(e?.ctrlKey || e?.metaKey)));
    if (!e?.shiftKey) anchor.current = file.name;
    setCursor(file.name);
    if (compact && shown && file.kind === "file" && !e?.shiftKey && !e?.ctrlKey && !e?.metaKey && findPanel("filePreview", {})?.api.isVisible) {
      setPreview(file.name);
    }
    focus();
  }

  function open(file: FileEntry) {
    if (file.kind === "folder") void visit(inside(dir, file.name));
    else {
      if (body.current) scroll.current = body.current.scrollTop;
      pick(file);
      if (compact && shown) openFilePreview();
      setPreview(file.name);
    }
  }

  function changeSort(key: SortBy) {
    setDesc(key === sort ? !desc : key !== "name");
    setSort(key);
  }

  // Select before refreshing so the new listing reveals the file even
  // when it sorts thousands of rows away from the current viewport.
  function refreshCreated(names: string[]) {
    if (names.length) {
      setSelected(names);
      setCursor(names[0]!);
      anchor.current = names[0]!;
    }
    return visit(dir);
  }

  async function newFolder() {
    const name = await prompt({
      title: "New folder", label: "Name", hint: dir, submit: "Create", maxLength: 255,
      validate: (s) => (s === "." || s === ".." || s.includes("/") ? "Enter a single folder name" : ""),
      run: (name) => bridge().call("files.mkdir", { ...target, dir, name }),
    });
    if (name && panel.current) {
      if (name.startsWith(".")) setHidden(true);
      setFilter("");
      await refreshCreated([name]);
    }
  }

  async function run<T>(what: string, total: number, doWork: (progress: Progress) => Promise<T>, prepare = false): Promise<T | undefined> {
    const slot = prepare ? "prepare" : "transfer";
    if (running.current[slot]) return;
    running.current[slot] = true;
    const update = prepare ? setPreparing : setJob;
    update({ text: what });
    try {
      return await doWork((n, stream) => update({ text: total > 1 ? what + " · " + n + " of " + total : what, stream }));
    } catch (e) {
      notify("error", errorText(e));
    } finally {
      running.current[slot] = false;
      update(undefined);
    }
  }

  function copy(files: FileEntry[]) {
    if (!files.length) return;
    void run("Copying to clipboard…", files.length, async (progress) => {
      if (await copyFiles(target, paths(files), progress)) {
        notify("success", "Copied " + (files.length === 1 ? files[0]!.name : files.length + " items") + " to the clipboard");
      }
    }, true);
  }

  async function send(op: Operation, destination: string, sources: string[]) {
    if (!sources.length) return;
    const what = op === "upload" ? "Uploading…" : op === "download" ? "Downloading…" : "Copying…";
    const id = request.current;
    await run(what, sources.length, async (progress) => {
      let results: string[] = [];
      try {
        results = await transfer(target, op, destination, sources, progress);
      } finally {
        // Refresh even on a partial copy, but never pull the user back.
        if (op !== "download" && dir === destination && id === request.current) {
          await refreshCreated(results.map(basename));
        }
      }
      if (results.length) notify("success", "Copied " + (results.length === 1 ? basename(results[0]!) : results.length + " items") + " to " + destination);
    });
  }

  async function paste(destination: string) {
    try {
      const found = await pasteFiles(target, (op, paths) => send(op, destination, paths));
      if (!found) notify("info", "Copy files or an image to the clipboard first.");
    } catch (e) { notify("error", errorText(e)); }
  }

  async function upload(directory = false) {
    const paths = await host.pick({ title: "Copy into " + dir, multiple: true, directory });
    if (paths.length) await send("upload", dir, paths);
  }

  async function download(files: FileEntry[]) {
    const [destination] = await host.pick({ title: "Download to folder", directory: true });
    if (destination) await send("download", destination, paths(files));
  }

  function drag(e: DragEvent, file: FileEntry) {
    if (job || !panel.current || !folder) return e.preventDefault();
    const files = markedNames.has(file.name) ? chosen : [file];
    const src = paths(files);
    if (!markedNames.has(file.name)) pick(file);
    fileDrag.current = trackDrag(e, panel.current, {
      folder,
      paths: src,
      pointerId: pointer.current,
      over: setOver,
      drop: (dest) => void send("copy", dest, src),
      eager: !preparing && prepareOnDrag(files),
      async prepare() {
        if (running.current.prepare) {
          notify("info", "Wait for the current file transfer to finish before dragging another selection.");
          return;
        }
        return run("Preparing files for drag…", src.length, (progress) => stage(target, src, progress), true);
      },
    }, fileDrag.current);
  }

  function dropTarget(destination: string) {
    function accept(e: DragEvent) {
      if (job || !hasFiles(e)) return;
      e.preventDefault();
      e.stopPropagation();
      e.dataTransfer.dropEffect = "copy";
      setOver(destination);
    }
    return {
      "data-file-dir": destination,
      onDragEnter: accept,
      onDragOver: accept,
      onDragLeave(e: DragEvent) {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver("");
      },
      onDrop(e: DragEvent) {
        if (!hasFiles(e)) return;
        e.preventDefault();
        e.stopPropagation();
        setOver("");
        const files = [...e.dataTransfer.files].map((f) => pathOf(f, e.currentTarget.ownerDocument)).filter(Boolean);
        const src = sourceOf(target, files);
        const item = (e.target as Element).closest<HTMLElement>(".file-item")?.dataset.filePath;
        if (src.op === "copy" && src.paths.some((path) => path === destination || path === item)) return;
        void send(src.op, destination, src.paths);
      },
    };
  }

  function menu(files: FileEntry[]): MenuItem[] {
    const one = files.length === 1 ? files[0] : undefined;
    const destination = one?.kind === "folder" ? inside(dir, one.name) : dir;
    return [
      ...(one ? [{ label: one.kind === "folder" ? "Open" : "Preview", icon: one.kind === "folder" ? <FolderOpen size={14} /> : <Eye size={14} />, hint: "Enter", run: () => open(one) }] : []),
      ...(files.length ? [
        { label: "Copy", icon: <Copy size={14} />, disabled: !!preparing, hint: modifier + "C", run: () => copy(files) },
        { label: files.length > 1 ? "Copy paths" : "Copy path", run: () => void copyText(paths(files).join("\n")) },
        { label: "Download…", icon: <Download size={14} />, disabled: !!job, run: () => void download(files) },
        { separator: true },
      ] : []),
      { label: destination === dir ? "Paste" : "Paste into folder", icon: <ClipboardPaste size={14} />, disabled: !!job, hint: destination === dir ? modifier + "V" : "", run: () => void paste(destination) },
      { label: "Upload files…", icon: <Upload size={14} />, disabled: !!job, run: () => void upload() },
      { label: "Upload folders…", disabled: !!job, run: () => void upload(true) },
      { label: "New folder…", icon: <FolderPlus size={14} />, run: () => void newFolder() },
      { separator: true },
      { label: "Show hidden files", checked: hidden, hint: mac ? "⌘⇧." : "Ctrl+H", run: () => setHidden(!hidden) },
      { label: "Refresh", icon: <RefreshCw size={14} />, hint: "F5", run: () => void visit(dir) },
    ];
  }

  function contextMenu(e: MouseEvent, file?: FileEntry) {
    focus();
    if (file && !selected.includes(file.name)) pick(file);
    if (!file) setSelected([]);
    openMenu(e, menu(file ? selected.includes(file.name) ? chosen : [file] : []));
  }

  function stepPreview(delta: number) {
    const files = entries.filter((f) => f.kind === "file");
    const next = files[files.findIndex((f) => f.name === preview) + delta];
    if (!next) return;
    setSelected([next.name]);
    setCursor(next.name);
    anchor.current = next.name;
    setPreview(next.name);
  }

  function closePreview() {
    setPreview("");
    // Removing the preview activates its previous tab. Return the keyboard
    // to the browser after that change, even when a terminal was behind it.
    requestAnimationFrame(() => {
      if (!panel.current) return;
      if (compact) findPanel("files", {})?.api.setActive();
      focus();
    });
  }

  function key(e: KeyboardEvent) {
    const main = mac ? e.metaKey : e.ctrlKey;
    const k = e.key.toLowerCase();
    const el = e.target as HTMLElement;
    const reading = el.closest(".file-reader");
    if (k === "f5" || (main && k === "r")) void visit(dir);
    else if (main && k === "l") { focus(); setEditing(true); }
    else if (el.closest("input, video, audio")) return;
    else if (main && k === "c") {
      if (el.ownerDocument.getSelection()?.toString()) return;
      copy(reading && shown ? [shown] : chosen);
    } else if (main && k === "v") void paste(dir);
    else if (inline || reading) {
      if (k === "escape" || k === " " || k === "backspace") closePreview();
      else if (k === "arrowright") stepPreview(1);
      else if (k === "arrowleft") stepPreview(-1);
      else return;
    } else if (main && k === "a") setSelected(entries.map((f) => f.name));
    else if (main && (mac ? e.shiftKey && (k === "." || k === ">") : k === "h")) setHidden(!hidden);
    else if ((main && k === "f") || k === "/") filterInput.current?.focus();
    else if (k === "backspace" || (e.altKey && k === "arrowup")) void visit(parentOf(dir));
    else if (e.altKey && k === "arrowleft" && back.length) void visit(back.at(-1)!, "back");
    else if (e.altKey && k === "arrowright" && forward.length) void visit(forward.at(-1)!, "forward");
    else if (k === "escape" && shown && !filter && chosen.length <= 1) closePreview();
    else if (k === "escape") { setSelected([]); setFilter(""); }
    else if (k === "enter" || k === " ") {
      if ((e.target as HTMLElement).closest("button")) return;
      if (chosen.length === 1) open(chosen[0]!);
    } else if (k.startsWith("arrow") || k === "home" || k === "end") {
      const cols = items.current?.columns() ?? 1;
      const at = entries.findIndex((f) => f.name === cursor);
      const delta = k === "arrowleft" ? -1 : k === "arrowright" ? 1 : k === "arrowdown" ? cols : -cols;
      const index = k === "end" ? entries.length - 1 : at < 0 || k === "home" ? 0 : Math.max(0, Math.min(entries.length - 1, at + delta));
      if (entries[index]) {
        pick(entries[index], e);
        items.current?.reveal(index);
      }
    } else return;
    e.preventDefault();
    e.stopPropagation();
  }

  if (!folder) return (
    <div className="files">
      {loading ? <Loading what="Opening workspace…" /> :
        <Empty title="Could not open the workspace" actions={<Button onClick={() => void visit("")}>Try again</Button>}>{problem}</Empty>}
    </div>
  );
  const parent = parentOf(dir);
  const parts = breadcrumbs(dir);
  const collapsed = compact && parts.length > 3;
  const selectedSize = chosen.reduce((sum, f) => sum + (f.kind === "file" ? f.size : 0), 0);
  const crumb = (path: string, name: string) => (
    <button key={path} type="button" {...dropTarget(path)} className={cx("file-crumb", path === dir && "is-current", over === path && "is-over")}
      data-tip={path} onClick={(e) => {
        e.stopPropagation();
        if (path === dir && !inline) setEditing(true);
        else { setPreview(""); void visit(path); }
      }}>
      {name}
    </button>
  );
  const reader = shown && (
    <div className="file-reader" tabIndex={0} aria-label="File preview">
      <div className="file-tools row">
        <IconButton tip="Previous file" onClick={() => stepPreview(-1)}><ChevronLeft size={15} /></IconButton>
        <IconButton tip="Next file" onClick={() => stepPreview(1)}><ChevronRight size={15} /></IconButton>
        <strong className="grow truncate" data-tip={inside(dir, shown.name)}>{shown.name}</strong>
        {compact && <span className="muted">{bytes(shown.size)}</span>}
        <IconButton tip="Download…" disabled={!!job} onClick={() => void download([shown])}><Download size={15} /></IconButton>
        <IconButton tip="Close preview" onClick={closePreview}><X size={15} /></IconButton>
      </div>
      <div className="file-content" onContextMenu={(e) => openMenu(e, menu([shown]))}>
        <FilePreview key={shown.name} file={shown} previews={previews} />
      </div>
    </div>
  );
  return (
    <div ref={panel} className={cx("files", compact && "is-compact")} tabIndex={0} aria-label="File browser" onKeyDown={key}
      onCopy={(e) => {
        const el = e.target as HTMLElement;
        if (el.closest("input, pre") || el.ownerDocument.getSelection()?.toString()) return;
        e.preventDefault();
        copy(el.closest(".file-reader") && shown ? [shown] : chosen);
      }}
      onPaste={(e) => {
        if ((e.target as HTMLElement).closest("input")) return;
        e.preventDefault();
        void paste(dir);
      }}>
      <header className="file-nav row">
        <IconButton tip="Back" disabled={!inline && !back.length} onClick={() => inline ? setPreview("") : void visit(back.at(-1)!, "back")}><ArrowLeft size={16} /></IconButton>
        <IconButton className="file-forward" tip="Forward" disabled={inline || !forward.length} onClick={() => void visit(forward.at(-1)!, "forward")}><ArrowRight size={16} /></IconButton>
        <IconButton tip="Parent folder" {...dropTarget(parent)} active={over === parent} disabled={parent === dir} onClick={() => void visit(parent)}><ArrowUp size={16} /></IconButton>
        <IconButton className="file-home" tip={"Workspace · " + folder.workspace} {...dropTarget(folder.workspace)} active={over === folder.workspace} onClick={() => { setPreview(""); void visit(folder.workspace); }}><House size={15} /></IconButton>
        {editing ? (
          <Input className="file-address" aria-label="Folder path" defaultValue={dir} autoFocus onFocus={(e) => e.target.select()} onBlur={() => setEditing(false)}
            onKeyDown={(e) => {
              if (e.key === "Escape") { setEditing(false); focus(); }
              if (e.key === "Enter") {
                const path = e.currentTarget.value;
                void visit(path.startsWith("/") ? path : inside(dir, path || "."));
                focus();
              }
            }} />
        ) : (
          <div className="file-address row" data-tip={"Edit path · " + modifier + "L"} onClick={() => setEditing(true)}>
            {collapsed && <IconButton size="sm" tip="Parent folders" onClick={(e) => {
              e.stopPropagation();
              openMenu(e.currentTarget, parts.slice(0, -2).reverse().map(({ name, path }) => ({ label: name, run: () => void visit(path) })));
            }}><Ellipsis size={14} /></IconButton>}
            {(collapsed ? parts.slice(-2) : parts).map(({ path, name }) => <span key={path}>{path !== "/" && <ChevronRight size={12} />}{crumb(path, name)}</span>)}
          </div>
        )}
        <IconButton className="file-refresh" tip="Refresh (F5)" busy={loading} disabled={loading} onClick={() => void visit(dir)}><RefreshCw size={14} /></IconButton>
        <div className="file-views row">
          <IconButton tip="Grid view" active={!list} aria-pressed={!list} onClick={() => { if (inline) setPreview(""); setList(false); }}><LayoutGrid size={15} /></IconButton>
          <IconButton tip="List view" active={list} aria-pressed={list} onClick={() => { if (inline) setPreview(""); setList(true); }}><List size={16} /></IconButton>
        </div>
      </header>
      {problem && <div className="file-error row"><span className="grow">{problem}</span><IconButton tip="Dismiss" onClick={() => setProblem("")}><X size={14} /></IconButton></div>}
      {reader && (compact ? <MainPreview onClose={() => setPreview("")}>{reader}</MainPreview> : reader)}
      {!inline && (
        <>
          <div className="file-tools file-actions row">
            <Button size="sm" variant="soft" aria-label="Upload" tip="Upload files…" icon={<Upload size={14} />} disabled={!!job} onClick={() => void upload()}>Upload</Button>
            <Button size="sm" className="file-wide" variant="ghost" aria-label="Download" tip="Download…" icon={<Download size={14} />} disabled={!chosen.length || !!job} onClick={() => void download(chosen)}>Download</Button>
            <IconButton className="file-new" tip="New folder…" onClick={() => void newFolder()}><FolderPlus size={15} /></IconButton>
            <i />
            <IconButton className="file-clipboard" tip={"Copy · " + modifier + "C"} disabled={!!preparing || !chosen.length} onClick={() => copy(chosen)}><Copy size={14} /></IconButton>
            <IconButton className="file-clipboard" tip={"Paste · " + modifier + "V"} disabled={!!job} onClick={() => void paste(dir)}><ClipboardPaste size={15} /></IconButton>
            <div className="spacer" />
            <label className="file-filter row">
              <Search size={13} />
              <input ref={filterInput} placeholder="Filter files" aria-label="Filter files" value={filter} onChange={(e) => setFilter(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Escape") { setFilter(""); focus(); }
                  if (e.key === "Enter" && entries[0]) pick(entries[0]);
                }} />
              {filter && <IconButton tip="Clear filter" size="sm" onClick={() => setFilter("")}><X size={12} /></IconButton>}
            </label>
            <IconButton className="file-wide" tip={hidden ? "Hide hidden files" : "Show hidden files"} active={hidden} aria-pressed={hidden} onClick={() => setHidden(!hidden)}>{hidden ? <Eye size={15} /> : <EyeOff size={15} />}</IconButton>
            <IconButton tip="Sort by" onClick={(e) => openMenu(e.currentTarget, sorts.map(([key, title]) => ({
              label: title, checked: sort === key, hint: sort === key ? desc ? "↓" : "↑" : "", run: () => changeSort(key),
            })))}><ArrowUpDown size={14} /></IconButton>
            <IconButton tip="File actions" onClick={(e) => openMenu(e.currentTarget, menu(chosen))}><Ellipsis size={16} /></IconButton>
          </div>
          <div ref={body} className={cx("file-content", list ? "file-list" : "file-grid", over === dir && "is-over")} {...dropTarget(dir)}
            onContextMenu={(e) => contextMenu(e)} onClick={() => { setSelected([]); focus(); }}>
            {list && entries.length > 0 && (
              <div className="file-columns">
                {sorts.map(([key, title]) => (
                  <button key={key} type="button" onClick={(e) => { e.stopPropagation(); changeSort(key); }}>
                    {title}{sort === key && (desc ? <ArrowDown size={11} /> : <ArrowUp size={11} />)}
                  </button>
                ))}
              </div>
            )}
            {!entries.length && (filter ? <Empty title="No matches" actions={<Button onClick={() => setFilter("")}>Clear filter</Button>}>Try another file name.</Empty> :
              <Empty icon={<FolderOpen size={22} />} title={folder.entries.length ? "Only hidden files" : "This folder is empty"}>
                {folder.entries.length ? "Use Show hidden files to see them." : "Drop files here or use Upload."}
              </Empty>)}
            <FileItems key={dir} ref={items} entries={entries} list={list} compact={compact} selected={selectedIndex}>
              {(file, index) => {
                const path = inside(dir, file.name);
                const marked = markedNames.has(file.name);
                const date = dates.format(file.time * 1000);
                const [stem, suffix] = nameParts(file);
                return (
                  <div key={file.name} role="option" aria-selected={marked} aria-label={file.name} aria-posinset={index + 1} aria-setsize={entries.length} draggable={file.kind !== "other"}
                    className={cx("file-item", marked && "is-selected", file.name.startsWith(".") && "is-hidden", over === path && "is-over")}
                    data-tip={file.name + " · " + (file.kind === "file" ? bytes(file.size) : typeLabel(file)) + " · " + date}
                    onPointerDown={(e) => { if (e.isPrimary) pointer.current = e.pointerId; }}
                    data-file-path={path} onDragStart={(e) => drag(e, file)} {...(file.kind === "folder" ? dropTarget(path) : {})}
                    onClick={(e) => { e.stopPropagation(); pick(file, e); }}
                    onDoubleClick={() => open(file)} onContextMenu={(e) => contextMenu(e, file)}>
                    <div className="file-main">
                      <Thumbnail file={file} list={list} previews={previews} />
                      <span className="file-name" dir="auto">{list ? <span className="truncate">{stem}</span> : <>{stem}<wbr /></>}{suffix}</span>
                    </div>
                    {list && <><span className="file-size">{file.kind === "file" ? bytes(file.size) : "—"}</span><span className="file-time">{date}</span></>}
                    {marked && chosen.length > 1 && <Check className="file-check" size={13} />}
                  </div>
                );
              }}
            </FileItems>
          </div>
        </>
      )}
      <footer className="file-status row">
        <Dot tone="success" /><span className="truncate file-instance" data-tip={refKey(target)}><span>{target.fleet}/</span>{target.instance}</span>
        <div className="spacer" />
        {status ? (
          <><Spinner size={12} /><span role="status" className="truncate" data-tip={status.text}>{status.text}</span>{status.stream && <IconButton tip="Cancel transfer" size="sm" onClick={() => status.stream?.cancel()}><X size={13} /></IconButton>}</>
        ) : (
          <span>{chosen.length ? <>{chosen.length} selected{selectedSize > 0 && <span className="file-total"> · {bytes(selectedSize)}</span>}</> : entries.length + (entries.length === 1 ? " item" : " items")}</span>
        )}
      </footer>
    </div>
  );
}

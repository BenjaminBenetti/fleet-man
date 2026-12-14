import {
  ArrowDown, ArrowLeft, ArrowRight, ArrowUp, ArrowUpDown, Check, ChevronLeft, ChevronRight, ClipboardPaste, Copy, Download,
  Ellipsis, Eye, EyeOff, FolderOpen, FolderPlus, House, LayoutGrid, List, Play, RefreshCw, Search, Upload, X,
} from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { DragEvent, KeyboardEvent, MouseEvent } from "react";
import { clipboardSource, copyFiles, sourceOf, stage, transfer, type Operation, type Progress, type Staged } from "../actions/files";
import { startInstance } from "../actions/instances";
import { bridge, errorText, type Stream } from "../api/client";
import { copyText, host, mac, pathOf } from "../api/host";
import { Previews } from "../lib/filePreviews";
import { basename, breadcrumbs, inside, listed, parentOf, selectFiles, typeLabel, type Directory, type FileEntry, type FileTarget, type SortBy } from "../lib/files";
import { bytes, isRunning, isStopped, parseRef, refKey, STATUS } from "../lib/instance";
import { useData, useInstance } from "../store/data";
import { notify, useActiveKey, useUI } from "../store/ui";
import { Button, cx, Dot, Empty, IconButton, Input, Spinner } from "../ui/basic";
import { hasFiles } from "../ui/dnd";
import { Loading, openMenu, prompt, type MenuItem } from "../ui/overlay";
import { FilePreview, Thumbnail } from "./filePreview";
import { trackDrag } from "./fileDrag";

const modifier = mac ? "⌘" : "Ctrl+";
const dates = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const sorts: [SortBy, string][] = [["name", "Name"], ["size", "Size"], ["time", "Modified"]];
type Job = { text: string; stream?: Stream };

export function FilesPanel() {
  const active = useActiveKey();
  const gen = useData((s) => s.conn?.gen);
  const ref = useMemo(() => active ? parseRef(active) : undefined, [active]);
  const instance = useInstance(ref);
  const containerId = instance?.containerId;
  const target = useMemo(() => ref && gen !== undefined ? { ...ref, gen, containerId } : undefined, [ref, gen, containerId]);
  const [list, setList] = useState(false);
  if (!instance || !target) return <Empty icon={<FolderOpen size={22} />} title="No active instance">Select an instance in the explorer to browse its files.</Empty>;
  if (!isRunning(instance)) return (
    <Empty icon={<FolderOpen size={22} />} title={active + " is " + STATUS[instance.status].word}
      actions={isStopped(instance) && <Button icon={<Play size={14} />} onClick={() => void startInstance(target)}>Start instance</Button>}>
      Files are available when the instance is running.
    </Empty>
  );
  return <Browser key={[gen, active, instance.containerId].join("|")} target={target} list={list} setList={setList} />;
}

function Browser({ target, list, setList }: { target: FileTarget; list: boolean; setList: (list: boolean) => void }) {
  const panel = useRef<HTMLDivElement>(null);
  const active = useUI((s) => s.activePanel === "files");
  const body = useRef<HTMLDivElement>(null);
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
  const stopDrag = useRef<() => void>(undefined);
  const ready = useRef<{ selection: Staged; folder: Directory; expires: number }>(undefined);
  const dir = folder?.dir ?? "";
  const entries = useMemo(() => listed(folder?.entries ?? [], filter, hidden, sort, desc), [folder, filter, hidden, sort, desc]);
  const shown = preview ? entries.find((f) => f.name === preview) : undefined;
  const previews = useMemo(() => new Previews(target, dir), [target, folder]);
  const markedNames = useMemo(() => new Set(selected), [selected]);
  const chosen = useMemo(() => {
    return entries.filter((f) => markedNames.has(f.name));
  }, [entries, markedNames]);
  const paths = (files: FileEntry[]) => files.map((f) => inside(dir, f.name));
  const focus = () => panel.current?.focus({ preventScroll: true });

  async function visit(path: string, direction?: "back" | "forward") {
    const id = ++request.current;
    setLoading(true);
    setEditing(false);
    setProblem("");
    try {
      const next = await bridge().call<Directory>("files.list", { ...target, dir: path });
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
      if (next.skipped) setProblem("Skipped " + next.skipped + (next.skipped === 1 ? " name" : " names") + " that can't be displayed as UTF-8.");
    } catch (e) {
      if (id === request.current) setProblem(errorText(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }

  useEffect(() => {
    void visit("");
    return () => {
      request.current++;
      stopDrag.current?.();
    };
  }, []);

  useLayoutEffect(() => {
    if (!shown && body.current) body.current.scrollTop = scroll.current;
  }, [!!shown]);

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
    if (address) address.scrollLeft = address.scrollWidth;
  }, [dir, editing]);

  function pick(file: FileEntry, e?: { shiftKey: boolean; ctrlKey: boolean; metaKey: boolean }) {
    setSelected(selectFiles(entries, selected, file.name, anchor.current, !!e?.shiftKey, !!(e?.ctrlKey || e?.metaKey)));
    if (!e?.shiftKey) anchor.current = file.name;
    setCursor(file.name);
    focus();
  }

  function open(file: FileEntry) {
    if (file.kind === "folder") void visit(inside(dir, file.name));
    else {
      if (body.current) scroll.current = body.current.scrollTop;
      pick(file);
      setPreview(file.name);
    }
  }

  function changeSort(key: SortBy) {
    setDesc(key === sort ? !desc : key !== "name");
    setSort(key);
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
      await visit(dir);
      setSelected([name]);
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

  function send(op: Operation, destination: string, sources: string[]) {
    if (!sources.length) return;
    const what = op === "upload" ? "Uploading…" : op === "download" ? "Downloading…" : "Copying…";
    const id = request.current;
    void run(what, sources.length, async (progress) => {
      let results: string[] = [];
      try {
        results = await transfer(target, op, destination, sources, progress);
      } finally {
        // Refresh even on a partial copy, but never pull the user back.
        if (op !== "download" && dir === destination && id === request.current) {
          await visit(dir);
          if (results.length) setSelected(results.map(basename));
        }
      }
      if (results.length) notify("success", "Copied " + (results.length === 1 ? basename(results[0]!) : results.length + " items") + " to " + destination);
    });
  }

  async function paste(destination: string) {
    try {
      const src = await clipboardSource(target);
      if (!src.paths.length) return notify("info", "Copy files in Fleet or your file manager first.");
      send(src.op, destination, src.paths);
    } catch (e) { notify("error", errorText(e)); }
  }

  async function upload(directory = false) {
    const paths = await host.pick({ title: "Copy into " + dir, multiple: true, directory });
    if (paths.length) send("upload", dir, paths);
  }

  async function download(files: FileEntry[]) {
    const [destination] = await host.pick({ title: "Download to folder", directory: true });
    if (destination) send("download", destination, paths(files));
  }

  function drag(e: DragEvent, file: FileEntry) {
    if (job || !panel.current || !folder) return e.preventDefault();
    const src = paths(markedNames.has(file.name) ? chosen : [file]);
    if (!markedNames.has(file.name)) pick(file);
    stopDrag.current?.();
    stopDrag.current = trackDrag(e, panel.current, src, setOver, (dest) => send("copy", dest, src), async () => {
      const recent = ready.current;
      if (recent && recent.folder === folder && Date.now() < recent.expires &&
          recent.selection.paths.length === src.length && src.every((p, i) => p === recent.selection.paths[i])) return recent.selection;
      return run("Preparing files for drag…", src.length, (progress) => stage(target, src, progress), true);
    }, (selection) => { ready.current = { selection, folder, expires: Date.now() + 30000 }; });
  }

  function dropTarget(destination: string) {
    return {
      "data-file-dir": destination,
      onDragOver(e: DragEvent) {
        if (job || !hasFiles(e)) return;
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = "copy";
        setOver(destination);
      },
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
        send(src.op, destination, src.paths);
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
    if (next) open(next);
  }

  function key(e: KeyboardEvent) {
    const main = mac ? e.metaKey : e.ctrlKey;
    const k = e.key.toLowerCase();
    if (k === "f5" || (main && k === "r")) void visit(dir);
    else if (main && k === "l") setEditing(true);
    else if ((e.target as HTMLElement).closest("input, video, audio")) return;
    else if (main && k === "c") {
      if (panel.current?.ownerDocument.getSelection()?.toString()) return;
      copy(chosen);
    } else if (main && k === "v") void paste(dir);
    else if (shown) {
      if (k === "escape" || k === " " || k === "backspace") setPreview("");
      else if (k === "arrowright") stepPreview(1);
      else if (k === "arrowleft") stepPreview(-1);
      else return;
    } else if (main && k === "a") setSelected(entries.map((f) => f.name));
    else if (main && (mac ? e.shiftKey && (k === "." || k === ">") : k === "h")) setHidden(!hidden);
    else if ((main && k === "f") || k === "/") filterInput.current?.focus();
    else if (k === "backspace" || (e.altKey && k === "arrowup")) void visit(parentOf(dir));
    else if (e.altKey && k === "arrowleft" && back.length) void visit(back.at(-1)!, "back");
    else if (e.altKey && k === "arrowright" && forward.length) void visit(forward.at(-1)!, "forward");
    else if (k === "escape") { setSelected([]); setFilter(""); }
    else if (k === "enter" || k === " ") {
      if ((e.target as HTMLElement).closest("button")) return;
      if (chosen.length === 1) open(chosen[0]!);
    } else if (k.startsWith("arrow") || k === "home" || k === "end") {
      const grid = body.current?.querySelector(".file-items");
      const cols = list || !grid ? 1 : grid.ownerDocument.defaultView!.getComputedStyle(grid).gridTemplateColumns.split(" ").length;
      const at = entries.findIndex((f) => f.name === cursor);
      const delta = k === "arrowleft" ? -1 : k === "arrowright" ? 1 : k === "arrowdown" ? cols : -cols;
      const index = k === "end" ? entries.length - 1 : at < 0 || k === "home" ? 0 : Math.max(0, Math.min(entries.length - 1, at + delta));
      if (entries[index]) {
        pick(entries[index], e);
        body.current?.querySelectorAll(".file-item")[index]?.scrollIntoView({ block: "nearest" });
      }
    } else return;
    e.preventDefault();
    e.stopPropagation();
  }

  if (!folder) return loading ? <Loading what="Opening workspace…" /> : (
    <Empty title="Could not open the workspace" actions={<Button onClick={() => void visit("")}>Try again</Button>}>{problem}</Empty>
  );
  const parent = parentOf(dir);
  const selectedSize = chosen.reduce((sum, f) => sum + (f.kind === "file" ? f.size : 0), 0);
  const crumb = (path: string, name: string) => (
    <button key={path} type="button" {...dropTarget(path)} className={cx("file-crumb", path === dir && "is-current", over === path && "is-over")}
      data-tip={path} onClick={(e) => { e.stopPropagation(); setPreview(""); void visit(path); }}>
      {name}
    </button>
  );
  return (
    <div ref={panel} className="files" tabIndex={0} aria-label="File browser" onKeyDown={key}
      onCopy={(e) => {
        if ((e.target as HTMLElement).closest("input, pre") || panel.current?.ownerDocument.getSelection()?.toString()) return;
        e.preventDefault();
        copy(chosen);
      }}
      onPaste={(e) => {
        if ((e.target as HTMLElement).closest("input")) return;
        e.preventDefault();
        void paste(dir);
      }}>
      <header className="file-nav row">
        <IconButton tip="Back" disabled={!shown && !back.length} onClick={() => shown ? setPreview("") : void visit(back.at(-1)!, "back")}><ArrowLeft size={16} /></IconButton>
        <IconButton className="file-forward" tip="Forward" disabled={!!shown || !forward.length} onClick={() => void visit(forward.at(-1)!, "forward")}><ArrowRight size={16} /></IconButton>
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
            {breadcrumbs(dir).map(({ path, name }) => <span key={path}>{path !== "/" && <ChevronRight size={12} />}{crumb(path, name)}</span>)}
          </div>
        )}
        <IconButton tip="Refresh (F5)" busy={loading} disabled={loading} onClick={() => void visit(dir)}><RefreshCw size={14} /></IconButton>
        <div className="file-views row">
          <IconButton tip="Grid view" active={!list} aria-pressed={!list} onClick={() => { setPreview(""); setList(false); }}><LayoutGrid size={15} /></IconButton>
          <IconButton tip="List view" active={list} aria-pressed={list} onClick={() => { setPreview(""); setList(true); }}><List size={16} /></IconButton>
        </div>
      </header>
      {problem && <div className="file-error row"><span className="grow">{problem}</span><IconButton tip="Dismiss" onClick={() => setProblem("")}><X size={14} /></IconButton></div>}
      {shown ? (
        <>
          <div className="file-tools row">
            <IconButton tip="Previous file" onClick={() => stepPreview(-1)}><ChevronLeft size={15} /></IconButton>
            <IconButton tip="Next file" onClick={() => stepPreview(1)}><ChevronRight size={15} /></IconButton>
            <strong className="grow truncate" data-tip={shown.name}>{shown.name}</strong>
            <IconButton tip="Download…" disabled={!!job} onClick={() => void download([shown])}><Download size={15} /></IconButton>
            <IconButton tip="Close preview" onClick={() => { setPreview(""); focus(); }}><X size={15} /></IconButton>
          </div>
          <div className="file-content" onContextMenu={(e) => contextMenu(e, shown)}>
            <FilePreview key={shown.name} file={shown} previews={previews} />
          </div>
        </>
      ) : (
        <>
          <div className="file-tools file-actions row">
            <Button size="sm" variant="soft" aria-label="Upload" tip="Upload files…" icon={<Upload size={14} />} disabled={!!job} onClick={() => void upload()}>Upload</Button>
            <Button size="sm" className="file-wide" variant="ghost" aria-label="Download" tip="Download…" icon={<Download size={14} />} disabled={!chosen.length || !!job} onClick={() => void download(chosen)}>Download</Button>
            <IconButton className="file-wide" tip="New folder…" onClick={() => void newFolder()}><FolderPlus size={15} /></IconButton>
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
            <div className="file-items" role="listbox" aria-label="Files" aria-multiselectable>
              {entries.map((file) => {
                const path = inside(dir, file.name);
                const marked = markedNames.has(file.name);
                const date = dates.format(file.time * 1000);
                return (
                  <div key={file.name} role="option" aria-selected={marked} aria-label={file.name} draggable={file.kind !== "other"}
                    className={cx("file-item", marked && "is-selected", file.name.startsWith(".") && "is-hidden", over === path && "is-over")}
                    data-tip={file.name + " · " + (file.kind === "file" ? bytes(file.size) : typeLabel(file)) + " · " + date}
                    onDragStart={(e) => drag(e, file)} {...(file.kind === "folder" ? dropTarget(path) : {})}
                    onClick={(e) => { e.stopPropagation(); pick(file, e); }}
                    onDoubleClick={() => open(file)} onContextMenu={(e) => contextMenu(e, file)}>
                    <div className="file-main">
                      <Thumbnail file={file} list={list} previews={previews} />
                      <span className="file-name" dir="auto">{file.name}</span>
                    </div>
                    {list && <><span className="file-size">{file.kind === "file" ? bytes(file.size) : "—"}</span><span className="file-time">{date}</span></>}
                    {marked && chosen.length > 1 && <Check className="file-check" size={13} />}
                  </div>
                );
              })}
            </div>
          </div>
        </>
      )}
      <footer className="file-status row">
        <Dot tone="success" /><span className="truncate" data-tip={refKey(target)}>{refKey(target)}</span>
        <div className="spacer" />
        {status ? (
          <><Spinner size={12} /><span role="status">{status.text}</span>{status.stream && <IconButton tip="Cancel transfer" size="sm" onClick={() => status.stream?.cancel()}><X size={13} /></IconButton>}</>
        ) : (
          <span>{chosen.length ? chosen.length + " selected" + (selectedSize ? " · " + bytes(selectedSize) : "") : entries.length + (entries.length === 1 ? " item" : " items")}</span>
        )}
      </footer>
    </div>
  );
}

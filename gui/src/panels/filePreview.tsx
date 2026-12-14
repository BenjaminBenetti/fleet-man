import { Archive, ArrowUpRight, File, FileAudio, FileCode2, FileImage, FileSpreadsheet, FileText, FileType, FileVideo, Folder, Play } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { create } from "zustand";
import { dockApi, findPanel, requestClose } from "../dock/dock";
import { openFilePreview } from "../dock/open";
import { formatOf, type FileEntry, typeLabel } from "../lib/files";
import { type Preview, type Previews, readLimit } from "../lib/filePreviews";
import { useUI } from "../store/ui";
import { cx, Empty, Spinner } from "../ui/basic";

function FileIcon({ file }: { file: FileEntry }) {
  const format = formatOf(file.name);
  const Icon = file.kind === "folder" ? Folder : format === "image" ? FileImage : format === "audio" ? FileAudio : format === "video" ? FileVideo :
    format === "font" ? FileType : format === "archive" ? Archive : /\.(csv|xlsx?|ods)$/i.test(file.name) ? FileSpreadsheet :
    format === "pdf" || format === "document" || /\.(txt|md|log)$/i.test(file.name) ? FileText : format === "text" ? FileCode2 : File;
  return <Icon className="file-symbol" strokeWidth={1.35} />;
}

/** A thumbnail is a small still, text, or peaks. Never keep a video, a
 * full-sized bitmap or a document viewer alive for every cell in the grid. */
function Sample({ preview }: { preview: Preview }) {
  if ("image" in preview) return <img src={preview.image} alt="" draggable={false} />;
  if ("text" in preview) return <pre>{preview.text}</pre>;
  if ("wave" in preview) return (
    <svg className="file-wave" viewBox="0 0 144 84" aria-hidden>
      {preview.wave.map((peak, i) => <rect key={i} x={i * 3} width={2} rx={1} y={41 - 38 * peak} height={2 + 76 * peak} />)}
    </svg>
  );
  return <Player {...preview} />;
}

function Player({ kind, media }: { kind: "audio" | "video"; media: Blob }) {
  const [url, setUrl] = useState<string>();
  useEffect(() => {
    const url = URL.createObjectURL(media);
    setUrl(url);
    return () => URL.revokeObjectURL(url);
  }, [media]);
  return kind === "video" ? <video controls src={url} /> : <audio controls src={url} />;
}

export function Thumbnail({ file, previews, list }: { file: FileEntry; previews: Previews; list: boolean }) {
  const el = useRef<HTMLSpanElement>(null);
  const [sample, setSample] = useState<Preview>();
  const format = formatOf(file.name);
  useEffect(() => {
    setSample(undefined);
    if (!el.current || !readLimit(file, false) || (list && format === "text")) return;
    const win = el.current.ownerDocument.defaultView!;
    const observer = new win.IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting && !cancel) {
        cancel = previews.load(file, false, (preview) => {
          observer.disconnect();
          setSample(preview);
        });
      } else if (!entry?.isIntersecting) {
        cancel?.();
        cancel = undefined;
      }
    });
    let cancel: (() => void) | undefined;
    observer.observe(el.current);
    return () => { observer.disconnect(); cancel?.(); };
  }, [file, format, list, previews]);

  return (
    <span ref={el} className={cx("file-thumb", file.kind === "folder" && "is-folder", !!sample && "has-sample")} data-format={format} aria-hidden>
      {file.kind === "folder" && !list ? <span className="folder-shape" /> : sample && !(list && "text" in sample) ? <Sample preview={sample} /> : <FileIcon file={file} />}
      {!list && file.kind === "file" && format !== "image" && <span className="file-format">{format === "video" && <Play size={9} fill="currentColor" />}{typeLabel(file)}</span>}
      {file.link && <ArrowUpRight className="file-link" size={14} />}
    </span>
  );
}

// Only the mount point crosses between panels. The browser owns the preview,
// selection, transfer jobs and keyboard handling, including across pop-outs.
const usePreviewSlot = create<{ attach?: (node: HTMLDivElement | null) => void }>(() => ({}));

export function FilePreviewPanel() {
  const attach = usePreviewSlot((s) => s.attach);
  useEffect(() => {
    // A saved layout can restore the tab, but never a previous file.
    if (!attach) void requestClose("filePreview");
  }, [attach]);
  return <div className="files" ref={attach} />;
}

export function MainPreview({ children, onClose }: { children: ReactNode; onClose: () => void }) {
  const [node, attach] = useState<HTMLDivElement | null>(null);
  const active = useUI((s) => s.activePanel === "filePreview");
  useLayoutEffect(() => {
    usePreviewSlot.setState({ attach });
    const panel = openFilePreview();
    const removed = dockApi()?.onDidRemovePanel((p) => { if (p === panel) onClose(); });
    return () => {
      removed?.dispose();
      usePreviewSlot.setState({ attach: undefined });
      if (panel && panel === findPanel("filePreview", {})) {
        // Navigating in the sidebar can close the reader. Keep typing in
        // the browser instead of handing the keyboard to the tab behind it.
        const active = dockApi()?.activePanel;
        void requestClose(panel.id);
        if (active?.id === "files" && active.api.isVisible) active.api.setActive();
      }
    };
  }, []);
  useLayoutEffect(() => {
    if (active && node && !node.contains(node.ownerDocument.activeElement)) node.querySelector<HTMLElement>(".file-reader")?.focus();
  }, [node, active]);
  return node && createPortal(children, node);
}

/** Space or double-click shows a larger preview. */
export function FilePreview({ file, previews }: { file: FileEntry; previews: Previews }) {
  const [sample, setSample] = useState<Preview | null>();
  useEffect(() => previews.load(file, true, (preview) => setSample(preview ?? null)), [file, previews]);
  if (sample === undefined) return <div className="loading"><Spinner />Reading {file.name}…</div>;
  if (!sample) return (
    <Empty title={file.size ? "No preview available" : "This file is empty"} icon={<FileIcon file={file} />}>
      {file.size > 0 && (formatOf(file.name) && !readLimit(file, true) ? "This file is too large to preview. Download it to open it on your computer." : "Download the file to open it on your computer.")}
    </Empty>
  );
  return (
    <div className="file-preview">
      <Sample preview={sample} />
      {"text" in sample && formatOf(file.name) === "text" && readLimit(file, true) < file.size &&
        <p className="muted">Showing the first 256 KiB. Download the file to read the rest.</p>}
    </div>
  );
}

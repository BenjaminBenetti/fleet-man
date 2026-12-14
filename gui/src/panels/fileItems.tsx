import { useImperativeHandle, useLayoutEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { fileWindow, type FileEntry } from "../lib/files";

export interface FileItemsHandle {
  columns(): number;
  reveal(index: number): void;
}

type Props = {
  ref: Ref<FileItemsHandle>;
  entries: FileEntry[];
  list: boolean;
  compact: boolean;
  selected: number;
  children: (file: FileEntry, index: number) => ReactNode;
};

const windowThreshold = 120;

// Small folders use their natural grid. For larger ones measure a few
// actual tiles so resizing, density changes and pop-outs all use the CSS
// layout, including the gap between rows.
export function FileItems({ ref, entries, list, compact, selected, children }: Props) {
  const grid = useRef<HTMLDivElement>(null);
  const count = entries.length;
  const windowed = count > windowThreshold;
  const [first, setFirst] = useState(0);
  const [layout, setLayout] = useState({ cols: 1, stride: 0, height: 0 });
  const { cols, stride, height } = layout;
  const { start, end, before, after } = windowed && stride
    ? fileWindow(count, cols, stride, first, height)
    : { start: 0, end: windowed ? 48 : count, before: 0, after: 0 };

  function view() {
    return grid.current!.closest<HTMLDivElement>(".file-content")!;
  }

  function columns() {
    const el = grid.current!;
    return list ? 1 : el.ownerDocument.defaultView!.getComputedStyle(el).gridTemplateColumns.split(" ").length;
  }

  function scrolled() {
    setFirst(Math.floor(view().scrollTop / stride) * cols);
  }

  function reveal(index: number) {
    if (index < 0 || index >= count) return;
    const item = grid.current!.children[index - start];
    if (item) item.scrollIntoView({ block: "nearest" });
    else if (stride) {
      view().scrollTop = Math.floor(index / cols) * stride;
      scrolled();
    }
  }

  useImperativeHandle(ref, () => ({ columns, reveal }));

  useLayoutEffect(() => {
    if (!windowed) return;
    const el = grid.current!;
    const viewport = view();
    const win = el.ownerDocument.defaultView!;
    function measure() {
      const item = el.firstElementChild;
      if (!item || !viewport.clientHeight) return;
      const gap = parseFloat(win.getComputedStyle(el).rowGap) || 0;
      const stride = item.getBoundingClientRect().height + gap;
      const cols = columns(), height = viewport.clientHeight;
      setLayout((old) => old.cols === cols && old.stride === stride && old.height === height ? old : { cols, stride, height });
    }
    measure();
    const observer = new win.ResizeObserver(measure);
    observer.observe(viewport);
    observer.observe(el);
    return () => observer.disconnect();
  }, [windowed, list, compact]);

  useLayoutEffect(() => {
    if (!windowed || !stride) return;
    // Keep the same file in view when the number or height of rows changes.
    const viewport = view();
    viewport.scrollTop = Math.floor(first / cols) * stride;
    reveal(selected);
    scrolled();
    viewport.addEventListener("scroll", scrolled);
    return () => viewport.removeEventListener("scroll", scrolled);
  }, [windowed, cols, stride]);

  return (
    <div style={{ paddingTop: before, paddingBottom: after }}>
      <div ref={grid} className={windowed ? "file-items is-windowed" : "file-items"} role="listbox" aria-label="Files" aria-multiselectable>
        {entries.slice(start, end).map((file, i) => children(file, start + i))}
      </div>
    </div>
  );
}

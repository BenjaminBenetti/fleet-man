// noVNC uses its module's own document for pointer capture and window for
// releasing pressed keys. Load it lazily in the window that owns the screen,
// including after a pop-out or a move back to the main window.
declare global {
  interface Window {
    loadDesktopViewer(): Promise<typeof import("@novnc/novnc")>;
  }
}

window.loadDesktopViewer = () => import("@novnc/novnc");

export {};

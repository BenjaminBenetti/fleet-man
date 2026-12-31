import { commands } from "../commands";
import { mac } from "../api/host";
import { openDialog } from "../store/ui";
import { Kbd } from "../ui/basic";
import { Dialog } from "../ui/overlay";

const TREE: [string, string][] = [
  ["↑ ↓  j k", "Move"], ["J K", "Next, previous instance"], ["→ ←  l h", "Show, hide sessions"], ["Space", "Expand or collapse"], ["Enter", "Open shell or session"], ["a", "New instance, session or automation"], ["n", "New fleet"],
  ["e", "Edit"], ["s", "Start or stop"], ["d", "Delete"], ["t", "Tag"], ["r", "Rename session, refresh"], ["R", "Rebuild"], ["C", "Clone"], ["c", "VS Code"], ["b", "Browser"], ["p", "Port forwards"], ["o", "External terminal"],
  ["L", "Logs"], ["P", "Open pull request"], ["S", "Ship pull request"], ["m", "Automations"], ["f", "Focus on one fleet"], ["/", "Filter"],
];

const MS = mac ? "⌘⇧" : "Ctrl+Shift+";
const APPLICATION: [string, string][] = [
  ["/", "Find a container"], ["Enter  Shift+Enter", "Next, previous match"], ["↑ ↓ ← →", "Move between blocks"],
  ["Shift+arrows", "Turn the map"], ["+  −", "Zoom"], ["0", "Fit the map"], ["Home", "First block"],
  ["C", "Collapse or expand a group"], ["L  Shift+L", "Next, previous dependency"], ["Enter", "Show details"], ["Esc", "Back or close"],
];
const DESKTOP: [string, string][] = [
  ["Ctrl+T", "Switch type in New session"],
  ["Ctrl+Alt+G", "Release keyboard and mouse"],
  ["Ctrl+Alt+M", "Capture mouse for 3D apps"],
  ["Esc", "Release a captured mouse"],
  [mac ? "⌘C  ⌘X  ⌘V" : "Ctrl+C  Ctrl+X  Ctrl+V", "Copy, cut or paste text"],
  ["Ctrl+Shift+C  Ctrl+Shift+V", "Copy or paste in a desktop terminal"],
  ["Ctrl+PgUp  Ctrl+PgDn", "Previous, next session after releasing the keyboard"],
];
const FILES: [string, string][] = [
  [mac ? "⌘C  ⌘V" : "Ctrl+C  Ctrl+V", "Copy, paste files"],
  [mac ? "⌘A" : "Ctrl+A", "Select all visible files"],
  [mac ? "⌘L" : "Ctrl+L", "Enter a folder path"],
  ["/", "Filter files"], [mac ? "⌘⇧." : "Ctrl+H", "Show or hide hidden files"],
  ["Enter  Space", "Open a folder or preview a file"], ["←  →", "Previous, next preview"],
  ["Esc", "Close preview or clear selection"], ["Backspace", "Parent folder"], ["F5", "Refresh folder"],
];
const PANES: [string, string][] = [
  [`${MS}D`, "Split right"], [`${MS}E`, "Split down"], [`${MS}Enter`, "Zoom"], [`${MS}[  ${MS}]`, "Previous, next pane"], [`${MS}F`, "Find"], [mac ? "⌘C  ⌘V" : "Ctrl+Shift+C  Ctrl+Shift+V", "Copy, paste"],
];

const WORKFLOW: [string, string][] = [
  ["a", "Add a stage"], ["c", "Send the result to a stage"], ["i", "Receive the trigger payload"], ["b", "Receive a previous result"], ["f", "Finish on a value"], ["r", "Loop back on a value"],
  ["e", "Make entry stage"], ["d", "Remove the stage"], ["s", "Save"], ["H", "Runs"], [mac ? "⌘Z  ⌘⇧Z" : "Ctrl+Z  Ctrl+Shift+Z", "Undo, redo"],
];

const TERM: [string, string][] = [
  ["Ctrl+Q  Ctrl+O", "Close the view; the session runs on"],
  ["Ctrl+PgUp  Ctrl+PgDn", "Previous, next session of the instance"],
  ["Ctrl+X c", "New tab"],
  [mac ? "⌘ click" : "Ctrl+click", "Open a link"],
  [mac ? "⌘V  Ctrl+V" : "Ctrl+V  Ctrl+Shift+V", "Attach a copied image in a coding agent"],
  ["Middle click", "Paste the selection"],
  ["Shift+drag", "Select when the program has the mouse"],
];

export function showKeys(): void {
  openDialog((close) => (
    <Dialog title="Keyboard shortcuts" size="xl" onClose={close}>
      <div className="keys">
        <KeyTable title="Everywhere" rows={commands().filter((c) => c.keys && !c.id.startsWith("pane.") && !c.id.startsWith("group.")).map((c) => [c.keys!, c.title])} more={[[`${MS}P`, "Command palette"], ["Ctrl+Tab", "Next tab"]]} />
        <KeyTable title="Explorer" rows={TREE} />
        <KeyTable title="Application" rows={APPLICATION} />
        <KeyTable title="Desktop sessions" rows={DESKTOP} />
        <KeyTable title="File browser" rows={FILES} />
        <KeyTable title="Terminals" rows={TERM} />
        <KeyTable title="Panes" rows={PANES} />
        <KeyTable title="Workflow editor" rows={WORKFLOW} />
      </div>
    </Dialog>
  ));
}

function KeyTable({ title, rows, more = [] }: { title: string; rows: [string, string][]; more?: [string, string][] }) {
  return (
    <section>
      <h3>{title}</h3>
      <dl>
        {[...more, ...rows].map(([k, v], i) => (
          <div key={i}>
            <dt>{k.split("  ").map((x) => <Kbd key={x}>{x}</Kbd>)}</dt>
            <dd>{v}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

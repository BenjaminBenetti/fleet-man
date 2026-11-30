// How files become input of a terminal.
const IMAGE = /\.(png|jpe?g|gif|webp)$/i;

const SHELL = /^-?(sh|bash|zsh|fish|dash|ash|ksh|mksh|tcsh|csh|nu|elvish|pwsh)$/;
const EDITOR = /^(vi|vim|vim\..+|nvim|view|vimdiff|hx|helix|emacs|emacsclient|nano|pico|micro|kak|joe|jed|mcedit|less|more|man)$/;

/** Whether the programs in front have a use of their own for Ctrl+V. */
export function keepsCtrlV(commands: string[]): boolean {
  const names = commands.map((c) => c.split("/").pop() ?? "");
  return names.some((n) => EDITOR.test(n)) || names.every((n) => SHELL.test(n));
}

/** Where a file goes in an instance: a name of its own, that needs no quotes. */
export function remotePath(path: string, id: string): string {
  const name = path.split(/[\\/]/).pop() || "file";
  const dot = name.lastIndexOf(".");
  const [stem, ext] = dot > 0 ? [name.slice(0, dot), name.slice(dot)] : [name, ""];
  const clean = (s: string) => s.replace(/[^\w.-]+/g, "_");
  return `/tmp/${clean(stem).replace(/^[-.]+/, "") || "file"}-${id}${clean(ext)}`;
}

/** What to paste: an image path alone, since agents look at one per paste. */
export function pastes(paths: string[]): string[] {
  const quoted = (p: string) => (/[^\w./:\\~-]/.test(p) ? `'${p.replaceAll("'", "'\\''")}'` : p);
  const out: string[] = [];
  let images = true;
  for (const p of paths) {
    const image = IMAGE.test(p);
    if (out.length && !image && !images) out[out.length - 1] += `${quoted(p)} `;
    else out.push(`${quoted(p)} `);
    images = image;
  }
  return out;
}

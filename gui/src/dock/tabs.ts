/** The text a tab shows: its title, with the instance under the name it is
 * called by now. */
export function tabText(title: string, ref: { fleet: string; instance: string } | undefined, called: string): string {
  if (ref && called && title.endsWith(` · ${ref.instance}`)) return title.slice(0, -ref.instance.length) + called;
  if (ref && called && title.startsWith(`${ref.instance} `)) return called + title.slice(ref.instance.length);
  return title;
}

/** names with tab id shown as name; "" gives the tab its own title back. */
export function withTabName(names: Record<string, string>, id: string, name: string): Record<string, string> {
  const next = { ...names };
  if (name.trim()) next[id] = name.trim();
  else delete next[id];
  return next;
}

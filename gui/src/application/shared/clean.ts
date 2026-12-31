// The entrance of the panel: every text of the live data goes through here once,
// so that no view has to think of secrets, colour codes or endless lines.
import type { App, AppGroup, AppNode, LogLine, Span, Trace } from "../model";
import { maskText, maskValue } from "./secrets";

/** Longer texts are cut: nobody reads them here, and they would hold up the window. */
export const CUT = 16_384;
const SHORT = 2_000;

// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;?]{0,40}[ -/]{0,4}[@-~]|\x1b\][^\x07\x1b]{0,4000}(?:\x07|\x1b\\)|\r/g;
const plain = (text: string, most: number) => maskText(text.slice(0, most).replace(ANSI, "").trimEnd());
const said = (text: string) => (text.length > SHORT ? `${plain(text, SHORT)}…` : plain(text, SHORT));

/** Works on each thing once: what did not change stays the same object. */
function once<T extends object>(clean: (x: T) => T): (x: T) => T {
  const done = new WeakMap<T, T>();
  return (x) => {
    let y = done.get(x);
    if (!y) { done.set(x, (y = clean(x))); done.set(y, y); }
    return y;
  };
}
const all = <T extends object>(clean: (x: T) => T) => once<readonly T[]>((list) => { const next = list.map(clean); return next.some((x, i) => x !== list[i]) ? next : list; });

const node = once<AppNode>((n) => {
  const reason = n.reason && said(n.reason), cause = n.cause && said(n.cause), name = said(n.name ?? "");
  const image = n.image && said(n.image), product = n.product && said(n.product), runtime = n.runtime && said(n.runtime);
  return reason === n.reason && cause === n.cause && name === n.name && image === n.image && product === n.product && runtime === n.runtime
    ? n : { ...n, name, reason, cause, image, product, runtime };
});
const cleanedNodes = all(node), cleanedGroups = all(once<AppGroup>((g) => {
  const name = said(g.name), where = g.where && said(g.where);
  return name === g.name && where === g.where ? g : { ...g, name, where };
}));
export const cleanApp = once<App>((a) => {
  const nodes = cleanedNodes(a.nodes) as AppNode[], groups = cleanedGroups(a.groups) as AppGroup[];
  return nodes === a.nodes && groups === a.groups ? a : { ...a, nodes, groups };
});

export const cleanLogs = all(once<LogLine>((l) => {
  const text = plain(l.text, CUT), cut = (l.cut ?? 0) + Math.max(0, l.text.length - CUT);
  return text === l.text && cut === (l.cut ?? 0) ? l : { ...l, text, ...(cut > 0 && { cut }) };
}));

const span = (s: Span): Span => ({
  ...s, name: said(s.name), ...(s.error !== undefined && { error: said(s.error) }),
  attributes: Object.fromEntries(Object.entries(s.attributes).map(([k, v]) => {
    const key = k.replace(ANSI, "");
    const value = v.slice(0, CUT).replace(ANSI, "");
    return [said(key), maskValue(key, v.length > CUT ? `${value}…` : value)];
  })),
});
export const cleanTraces = all(once<Trace>((t) => ({ ...t, name: said(t.name), spans: t.spans.map(span) })));

export const cleanText = said;

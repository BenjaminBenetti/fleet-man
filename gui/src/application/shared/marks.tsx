// The small signs: what state something is in, and what it is.
import { Activity, AppWindow, Boxes, Cloud, Cog, Container, Database, Globe, HardDrive, KeyRound, ListChecks, Mail, Mails, Radio, Router, Search, SquareTerminal, Zap, type LucideIcon } from "lucide-react";
import type { AppGroup, AppNode, Kind } from "../model";
import { letters, markOf, tileOf } from "./products";
import type { Sign } from "./words";

/** The shape of a mark says the state; its colour only repeats it. */
export function Mark({ state, size = 12 }: { state: Sign; size?: number }) {
  return (
    <svg className={`av-mark is-${state}`} width={size} height={size} viewBox="0 0 12 12" aria-hidden>
      {state === "running" && <circle className="av-fill" cx="6" cy="6" r="3.7" />}
      {state === "starting" && <><circle className="av-line-faint" cx="6" cy="6" r="4.2" /><path className="av-stroke" d="M6 1.8A4.2 4.2 0 0 1 9.7 8" /></>}
      {state === "unhealthy" && <><path className="av-fill av-join" d="M6 1.2 11.2 10.5H.8Z" /><path className="av-cut" d="M6 4.6v2.7M6 9v.1" /></>}
      {state === "failing" && <><path className="av-fill" d="M3.8.7h4.4l3.1 3.1v4.4L8.2 11.3H3.8L.7 8.2V3.8Z" /><path className="av-cut" d="m4.2 4.2 3.6 3.6m0-3.6L4.2 7.8" /></>}
      {state === "stopped" && <rect className="av-stroke" x="2.2" y="2.2" width="7.6" height="7.6" rx="1.6" />}
      {state === "partly" && <><rect className="av-stroke" x="1.8" y="1.8" width="8.4" height="8.4" rx="1.8" /><circle className="av-fill" cx="6" cy="6" r="1.9" /></>}
      {state === "completed" && <path className="av-stroke" d="m2.2 6.4 2.6 2.6 5-5.6" />}
      {state === "absent" && <circle className="av-stroke av-dashes" cx="6" cy="6" r="4.3" />}
      {state === "unknown" && <path className="av-stroke" d="M4 4.2a2 2 0 1 1 2.9 1.8C6.2 6.4 6 6.7 6 7.3M6 9.7v.1" />}
    </svg>
  );
}
/** A call that failed: a plain cross. The eight-cornered sign is for a container. */
export const Failed = ({ size = 12 }: { size?: number }) => <svg className="av-mark is-failing" width={size} height={size} viewBox="0 0 12 12" aria-hidden><path className="av-stroke" d="m3 3 6 6m0-6-6 6" /></svg>;

type Look = Kind | "group";
const ICONS: Partial<Record<Look, LucideIcon>> = {
  worker: Cog, job: ListChecks, web: Globe, proxy: Router, database: Database, cache: Zap, queue: Mails, search: Search, storage: HardDrive,
  observability: Activity, collector: Radio, identity: KeyRound, mail: Mail, admin: AppWindow, process: SquareTerminal, external: Cloud, group: Boxes, unknown: Container,
};
/** The product's own mark, else a letter tile. With no product, use a kind
 * icon or the node's initials. In a 24x24
 * box around the origin. */
export function Glyph({ node: n, look, name }: { node?: AppNode; look: Look; name: string }) {
  const product = n?.product ?? n?.runtime;
  const mark = markOf(product);
  if (mark) return <path className="av-brand" d={mark} transform="translate(-12 -12)" />;
  const Icon = Object.hasOwn(ICONS, look) ? ICONS[look] : undefined;
  if (product || !Icon || (look === "unknown" && n)) return <text className="av-letters" y="0.360em" textAnchor="middle">{product ? tileOf(product) : letters(name)}</text>;
  return <Icon className="av-icon" x={-12} y={-12} width={24} height={24} strokeWidth={1.7} />;
}
/** The same outside the map. */
export const NodeIcon = ({ n, size = 16 }: { n: AppNode; size?: number }) => <svg className="av-node-icon" width={size} height={size} viewBox="-12 -12 24 24" aria-hidden><Glyph node={n} look={n.kind} name={n.name} /></svg>;

export function GroupIcon({ kind, size = 13 }: { kind: AppGroup["kind"] | undefined; size?: number }) {
  if (kind === "kubernetes") return <svg className="av-sort" width={size} height={size} viewBox="0 0 24 24" aria-hidden><path d="M12 2.2 20.1 6.1 22.1 14.9 16.5 21.9H7.5L1.9 14.9 3.9 6.1Z" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinejoin="round" /><circle cx="12" cy="12.6" r="2.7" fill="none" stroke="currentColor" strokeWidth="2" /></svg>;
  const Icon = kind === "instance" ? SquareTerminal : kind === "containers" ? Container : kind ? Boxes : Cloud;
  return <Icon className="av-sort" size={size} aria-hidden />;
}

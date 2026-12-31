// A dotted line comes from a Compose declaration. It says nothing about traffic.
import { ArrowRight, FileCode2 } from "lucide-react";
import type { AppEdge } from "../model";
import { cx } from "../shared/kit";
import { Mark } from "../shared/marks";
import { STATE, stateOf } from "../shared/words";
import { useDetail } from "./context";
import { moveFocus, Section } from "./parts";

interface EdgeProps {
  edge: AppEdge;
  gone: boolean;
  /** A line between collapsed groups may stand for several dependencies. */
  among: readonly AppEdge[];
  onPick: (id: string) => void;
}

export function EdgeView({ edge, gone, among, onPick }: EdgeProps) {
  const d = useDetail();
  const group = d.app.groups.find((g) => g.id === d.nodes.get(edge.from)?.group);
  const services = [edge.from, edge.to].flatMap((id) => d.nodes.get(id) ?? []);
  return (
    <div className="av-d-body av-d-edge">
      <div className="av-d-col">
        {among.length > 1 && (
          <Section title={`${among.length} dependencies on this line`}>
            <div className="av-d-among" onKeyDown={(e) => moveFocus(e, "button")}>
              {among.map((e) => (
                <button key={e.id} type="button" className={cx(e.id === edge.id && "is-on")} aria-current={e.id === edge.id || undefined} onClick={() => onPick(e.id)}>
                  <span className="truncate">{d.name(e.from)}</span><ArrowRight size={12} aria-label="depends on" /><span className="truncate">{d.name(e.to)}</span>
                </button>
              ))}
            </div>
          </Section>
        )}
        <p className="av-d-how">
          <FileCode2 size={15} aria-hidden />
          <span><b>Declared in Compose.</b> {gone
            ? `${d.name(edge.from)} depended on ${d.name(edge.to)}.`
            : `${group?.where ?? "The Compose file"} says that ${d.name(edge.from)} depends on ${d.name(edge.to)}.`}</span>
        </p>
        <Section title="What this means">
          <p>Compose starts the dependency first. The dotted line shows this startup order even when a service is stopped.</p>
        </Section>
        {services.length > 0 && (
          <Section title="Services">
            <div className="av-d-among">
              {services.map((n) => (
                <button key={n.id} type="button" onClick={() => d.go({ selection: { type: "node", id: n.id }, tab: "overview" })}>
                  <span className="truncate">{n.name}</span>
                  <span className="spacer" />
                  <Mark state={stateOf(n)} size={11} />
                  <span className="muted">{STATE[stateOf(n)].word}</span>
                </button>
              ))}
            </div>
          </Section>
        )}
      </div>
    </div>
  );
}

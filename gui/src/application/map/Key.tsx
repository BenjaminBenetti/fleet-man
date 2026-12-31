// What the signs on the map mean, for what is on it now.
import { X } from "lucide-react";
import { useId } from "react";
import { Drawing } from "./Blocks";
import { HOME, viewOf } from "./camera";
import { UNIT } from "./geometry";
import { IconButton } from "../shared/kit";
import { Glyph, Mark } from "../shared/marks";
import type { Scene } from "./prepare";
import { FOOT, footprint, solid, type Form } from "./shapes";
import { isFailing, KIND, sentence, share, STATE, type State } from "../shared/words";
import type { AppNode, Kind } from "../model";

const view = viewOf(HOME);
/** A mark one often sees on such a block. */
const TYPICAL: Partial<Record<Form, string>> = { database: "postgresql", cache: "redis", queue: "rabbitmq", search: "opensearch", storage: "minio", proxy: "nginx", identity: "keycloak", observability: "grafana", collector: "opentelemetry" };
function Shape({ form, state = "running", ring }: { form: Form; state?: State; ring?: string }) {
  const id = `av-key${useId().replace(/\W/g, "")}`, s = solid(form, state, undefined, HOME.pitch), g = s.glyph, like = { product: TYPICAL[form], runtime: form === "service" ? "nodejs" : undefined } as AppNode;
  return (
    <svg className="av-key-shape" width="40" height="36" viewBox={`${-0.74 * UNIT} ${-0.88 * UNIT} ${1.48 * UNIT} ${1.34 * UNIT}`} aria-hidden>
      {ring && <path className={`av-ring is-${ring}`} d={footprint(FOOT[form], view, 0.17)} />}
      <Drawing id={id} solid={s} view={view} state={form === "external" ? "outside" : state} />
      {g.size > 0 && <g transform={view.plane(g.at, g.u, g.v, (g.size * 64) / 24)} className="av-glyph"><Glyph node={TYPICAL[form] || form === "service" ? like : undefined} look={form} name="" /></g>}
    </svg>
  );
}
const Sample = ({ name }: { name: string }) => (
  <svg className={`av-line ${name}`} width="40" height="12" viewBox="0 0 40 12" aria-hidden>
    <path className="av-wire" d="M1 6H33" strokeWidth="2" />
    {name.includes("traces") ? <path className="av-head" d="M39 6 31 2.5V9.5Z" /> : <path className="av-head is-open" d="M33 2.5 38 6 33 9.5" />}
  </svg>
);

const SEEN: State[] = ["failing", "unhealthy", "starting", "stopped", "absent", "completed", "unknown"];
export function Key({ scene, onClose }: { scene: Scene; onClose: () => void }) {
  const error = scene.lines.find((l) => !l.plumbing && isFailing(l))?.errors;
  const forms = [...new Set(scene.items.map((i) => i.form))].filter((f) => f !== "group").sort((a, b) => ORDER.indexOf(a) - ORDER.indexOf(b)), states = new Set(scene.items.map((i) => i.state));
  return (
    <aside className="av-key" aria-label="What the signs mean">
      <header><h4>What the signs mean</h4><IconButton size="sm" tip="Close" icon={<X size={13} />} onClick={onClose} /></header>
      <section>
        <h5>States</h5>
        <span><Shape form="service" />Running, no sign</span>
        {SEEN.filter((s) => s !== "unknown" || states.has(s)).map((s) => <span key={s}><i className="av-key-state"><Shape form="service" state={s} ring={s === "failing" || s === "unhealthy" || s === "unknown" ? s : undefined} /><Mark state={s} /></i>{STATE[s].word}</span>)}
        <span><i className="av-key-state"><Shape form="service" state="stopped" ring="stopped" /><Mark state="stopped" /></i>Stopped after an error or still called</span>
      </section>
      <section>
        <h5>Lines</h5>
        <span><Sample name="is-traces" />Calls seen in traces, thicker for more. Dots move with them</span>
        <span><Sample name="is-traces is-failing" />Some of these calls fail</span>
        <span><Sample name="is-sockets" />Open connection, call rate unknown</span>
        <span><Sample name="is-sockets is-past" />Was connected, one side does not run now</span>
        <span><Sample name="is-declared" />Points to a dependency declared in Compose</span>
        {scene.lines.some((l) => l.plumbing) && <span><Sample name="is-sockets is-plumbing" />Carries telemetry to a collector</span>}
        <span><i className="av-chip is-failing">{error === undefined ? "%" : share(error)} fail</i>Share of the calls that fail</span>
      </section>
      <section>
        <h5>Kinds</h5>
        {forms.map((f) => <span key={f}><Shape form={f} />{sentence(KIND[f as Kind])}</span>)}
      </section>
    </aside>
  );
}
const ORDER: Form[] = ["web", "proxy", "service", "worker", "job", "process", "database", "cache", "queue", "search", "storage", "identity", "mail", "observability", "collector", "admin", "unknown", "external"];

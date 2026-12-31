// Which instance the panel shows. All of them can be chosen, by fleet; one that
// does not run says so.
import { ChevronDown } from "lucide-react";
import { openMenu, type MenuItem } from "../shared/kit";
import { Mark } from "../shared/marks";
import type { State } from "../shared/words";

export interface InstanceChoice {
  key: string;
  containerId?: string;
  fleet: string;
  name: string;
  state: Extract<State, "running" | "starting" | "stopped" | "failing" | "unknown">;
  /** Its state in the app's own words, when it does not run: "rebuilding". */
  word?: string;
}

export function InstancePicker({ instances, at, onPick }: { instances: readonly InstanceChoice[]; at: string; onPick: (key: string) => void }) {
  const now = instances.find((i) => i.key === at), fleets = [...new Set(instances.map((i) => i.fleet))];
  const items = (): MenuItem[] => fleets.flatMap((fleet, k): MenuItem[] => [
    ...(k ? [{ separator: true }] : []),
    { heading: fleet },
    ...instances.filter((i) => i.fleet === fleet).map((i): MenuItem => ({
      label: <span className="av-p-choice"><Mark state={i.state} size={11} />{i.name}</span>, checked: i.key === at, hint: i.state === "running" ? undefined : i.word ?? i.state, run: () => onPick(i.key),
    })),
  ]);
  return (
    <button type="button" className="av-p-at" disabled={!instances.length} aria-haspopup="menu" aria-label={now ? `Instance ${now.name} of ${now.fleet}, ${now.word ?? now.state}. Choose another` : "Choose an instance"} onClick={(e) => openMenu(e.currentTarget, items())}>
      {now ? <><Mark state={now.state} size={11} /><span className="av-p-fleet">{now.fleet}</span><i aria-hidden>/</i><b className="truncate">{now.name}</b></> : <b>Choose an instance</b>}
      <ChevronDown size={13} aria-hidden />
    </button>
  );
}

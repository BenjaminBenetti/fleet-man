// Saving fleet settings and the config, one field at a time.
import { bridge, errorText, type DeepPartial } from "../api/client";
import type { Config, FleetSettings, MutationReply } from "../api/proto.gen";
import { withWarnings } from "../lib/instance";
import { data } from "../store/data";
import { notify } from "../store/ui";

/** Changes fields of a fleet's settings; null unsets one. */
export async function patchFleet(fleet: string, patch: { [K in keyof FleetSettings]?: FleetSettings[K] | null }, done = ""): Promise<boolean> {
  try {
    const r = await bridge().call<Partial<MutationReply>>("settings.patch", { fleet, patch });
    const text = withWarnings(done, r.warnings);
    if (text) notify(r.warnings?.length ? "warning" : "success", text);
    return true;
  } catch (e) {
    notify("error", `Failed to save: ${errorText(e)}`);
    return false;
  }
}

/** Runs a bridge method that saves a fleet's settings, and shows its warnings. */
export async function saved(method: string, params: unknown): Promise<void> {
  const r = await bridge().call<Partial<MutationReply> | null>(method, params);
  for (const w of r?.warnings ?? []) notify("warning", w);
}

/** Changes fields of the config. A merge patch: null unsets a field. */
export async function patchConfig(patch: DeepPartial<Config> | Record<string, unknown>, done = ""): Promise<boolean> {
  if (!data().config) {
    notify("warning", "The daemon's settings have not loaded yet");
    return false;
  }
  try {
    await bridge().call("config.patch", patch);
    if (done) notify("success", done);
    return true;
  } catch (e) {
    notify("error", `Failed to save: ${errorText(e)}`);
    return false;
  }
}

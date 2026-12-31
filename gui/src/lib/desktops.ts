import type { DesktopEnvironment, DesktopSession } from "../api/proto.gen";

export const desktopLabel = (d: DesktopSession) => d.environmentName || d.environment;

/** Prefer an installed desktop on first use. An unavailable choice remains
 * selectable so the form can explain why it cannot be created. */
export function chooseDesktop(options: DesktopEnvironment[], picked: string): DesktopEnvironment | undefined {
  return options.find((e) => e.id === picked)
    ?? options.find((e) => e.installed && !e.unavailableReason)
    ?? options.find((e) => !e.unavailableReason)
    ?? options[0];
}

/** A preview only. Leave the actual allocation to the instance so concurrent
 * submissions with a blank name get distinct desktops. */
export function nextDesktopName(sessions: DesktopSession[], environment: string): string {
  const taken = new Set(sessions.map((d) => d.name));
  let n = 1;
  while (taken.has(`${environment}-${n}`)) n++;
  return `${environment}-${n}`;
}

export function desktopNameProblem(name: string, sessions: DesktopSession[], except?: string): string {
  const value = name.trim();
  if ([...value].length > 64) return "A desktop name can have up to 64 characters";
  if (/\p{Cc}/u.test(value)) return "A desktop name cannot contain control characters";
  if (sessions.some((d) => d.id !== except && d.name === value)) return `A desktop named ${value} already exists`;
  return "";
}

// Shared controls and formatters used by the application panel.
export { Badge, Button, Callout, cx, IconButton, KeyValue, Segmented, Select, Spinner, Toggle } from "../../ui/basic";
export { Boundary } from "../../dock/Boundary";
export { confirm, openMenu, type MenuItem } from "../../ui/overlay";
export { copyText } from "../../api/host";
export { notify } from "../../store/ui";
export { type Tone } from "../../lib/instance";
import { cpu, memory } from "../../lib/instance";
/** What a container uses, as the rest of the app says it: a share of a core, bytes. */
export const cpuOf = (percent: number): string => cpu(percent * 10);
export const memoryOf = (bytes: number): string => memory(bytes / 1024 / 1024);

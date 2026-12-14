import "@fontsource-variable/inter/index.css";
import "@fontsource-variable/jetbrains-mono/index.css";
import "@xterm/xterm/css/xterm.css";
import "./styles/base.css";
import "./styles/app.css";
import "./styles/pages.css";
import "./styles/files.css";
import { createRoot } from "react-dom/client";
import { startBridge } from "./api/client";
import { host } from "./api/host";
import { App } from "./App";
import { Boundary } from "./dock/Boundary";
import { trackWindow, setWindowKeys } from "./dock/Shell";
import { installKeys, windowKey } from "./keys";
import { startPluginAgent } from "./plugin/agent";
import { startAsks } from "./plugin/asks";
import { shareModules } from "./plugin/modules";
import { startSignals } from "./plugin/signals";
import { startPlugins } from "./plugin/store";
import { connectData } from "./store/data";
import { startRegistries } from "./store/registries";
import { loadPrefs, notify } from "./store/ui";
import { startThemes } from "./theme/current";
import { Button, Empty } from "./ui/basic";
import { installTooltips } from "./ui/overlay";

const bridge = startBridge(host.init.ws);
connectData();
shareModules();
startPlugins();
startRegistries();
startPluginAgent();
startAsks();
bridge.on<{ level: "info" | "success" | "warning" | "error"; message: string }>("notify", (n) => notify(n.level, n.message));
bridge.connect();
startThemes();
startSignals();
installTooltips(document);
installKeys();
setWindowKeys(windowKey);
trackWindow(window);

const report = (message: string) => void bridge.call("app.log", { message }).catch(() => undefined);
window.addEventListener("error", (e) => report(`${e.message} ${e.error instanceof Error ? (e.error.stack ?? "") : ""}`));
window.addEventListener("unhandledrejection", (e) => report(`unhandled: ${e.reason instanceof Error ? (e.reason.stack ?? e.reason.message) : String(e.reason)}`));

const root = document.getElementById("root");
if (root) createRoot(root).render(
  <Boundary broken={(e, retry) => <Empty title="Fleet's window broke" actions={<><Button onClick={retry}>Try again</Button><Button onClick={() => window.location.reload()}>Reload</Button></>}>{e.message}</Empty>}><App /></Boundary>,
);
void loadPrefs().catch((e: unknown) => notify("error", `Could not load preferences: ${String(e)}`));

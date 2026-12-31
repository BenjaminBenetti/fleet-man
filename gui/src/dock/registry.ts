import type { ComponentType } from "react";
import type { PanelKind } from "./dock";
import { ExplorerPanel } from "../panels/explorer";
import { GroupPanel } from "../panels/group";
import { DesktopPanel } from "../panels/desktop";
import { ActivityPanel, DashboardPanel, InspectorPanel, LocalPanel, LogsPanel, PortsPanel, ShellPanel } from "../panels/simple";
import { ArmadaPanel } from "../panels/armada";
import { SettingsPanel } from "../panels/settings";
import { FleetPanel } from "../panels/fleet";
import { AutomationPanel, TriggerLogsPanel } from "../panels/automation";
import { RunsPanel } from "../panels/runs";
import { WorkflowPanel } from "../panels/workflow";
import { PluginPanel } from "../plugin/panel";
import { EditorPanel } from "../panels/editor";
import { ApplicationPanel } from "../panels/application";
import { FilesPanel } from "../panels/files";
import { FilePreviewPanel } from "../panels/filePreview";

/** Every kind of dock panel. */
export const PANELS: Record<PanelKind, ComponentType<never>> = {
  explorer: ExplorerPanel,
  dashboard: DashboardPanel,
  inspector: InspectorPanel,
  application: ApplicationPanel,
  files: FilesPanel,
  filePreview: FilePreviewPanel,
  activity: ActivityPanel as ComponentType<never>,
  ports: PortsPanel,
  armada: ArmadaPanel,
  settings: SettingsPanel as ComponentType<never>,
  group: GroupPanel as ComponentType<never>,
  desktop: DesktopPanel as ComponentType<never>,
  shell: ShellPanel as ComponentType<never>,
  local: LocalPanel as ComponentType<never>,
  logs: LogsPanel as ComponentType<never>,
  editor: EditorPanel as ComponentType<never>,
  triggerLogs: TriggerLogsPanel as ComponentType<never>,
  fleet: FleetPanel as ComponentType<never>,
  automation: AutomationPanel as ComponentType<never>,
  workflow: WorkflowPanel as ComponentType<never>,
  runs: RunsPanel as ComponentType<never>,
  plugin: PluginPanel as ComponentType<never>,
};

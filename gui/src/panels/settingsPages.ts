// The pages of the settings, for the panel and the palette.
import { Anchor, Bot, Boxes, CircleHelp, Globe, LayoutTemplate, Library, Mic as MicIcon, Network, Palette, Puzzle, Server, Settings2, Ship, Terminal, Volume2, Wrench } from "lucide-react";

export const PAGES = [
  ["appearance", "Appearance", Palette, "theme color font density scale window terminal cursor"],
  ["layouts", "Window layouts", LayoutTemplate, "arrangement dock panels save switch rename delete"],
  ["general", "General", Settings2, "tmux vim keys help text update notifications theme"],
  ["dotfiles", "Dotfiles", Terminal, "repository install script"],
  ["codespaces", "Codespaces", Server, "github machine"],
  ["kubernetes", "Kubernetes", Ship, "cluster context namespace storage registry"],
  ["browser", "Browser", Globe, "multiple auto switch"],
  ["microphone", "Microphone", MicIcon, "voice audio input"],
  ["output", "Audio output", Volume2, "speaker sound"],
  ["status", "Agent status lines", Bot, "claude codex mod"],
  ["plugins", "Plugins", Puzzle, "pane panel create custom extension agent"],
  ["registries", "Plugin Registries", Library, "plugin registry git repository catalog install update source team"],
  ["remote", "Remote access", Network, "mcp gateway webhook registry token ssh grpc yap man fleet admiral"],
  ["armada", "Armada", Anchor, "remote fleets"],
  ["tools", "Tools", Wrench, "docker devcontainer gh coder"],
  ["daemon", "Daemon", Boxes, "logs restart fleetd"],
  ["help", "Help", CircleHelp, "doctor keys shortcuts about"],
] as const;

export type PageId = (typeof PAGES)[number][0];

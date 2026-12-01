// What plugins import is the window's own modules: there is one React, one store
// and one copy of every component (internal/gui/plugins, build.go).
import * as flow from "@xyflow/react";
import * as lucide from "lucide-react";
import * as react from "react";
import * as reactDom from "react-dom";
import * as reactDomClient from "react-dom/client";
import * as jsxRuntime from "react/jsx-runtime";
import * as yaml from "yaml";
import * as zustand from "zustand";
import * as shallow from "zustand/react/shallow";
import * as api from "./api";

const own = import.meta.glob<object>(["/src/**/*.{ts,tsx}", "!/src/**/*.test.*", "!/src/main.tsx", "!/src/plugin/modules.ts"], { eager: true });

/** By the name that they are imported by. scripts/build.mjs lists them too. */
export const modules: Record<string, object> = {
  "fleet": api,
  "react": react, "react/jsx-runtime": jsxRuntime, "react-dom": reactDom, "react-dom/client": reactDomClient,
  "lucide-react": lucide, "zustand": zustand, "zustand/react/shallow": shallow, "@xyflow/react": flow, "yaml": yaml,
  ...Object.fromEntries(Object.entries(own).map(([path, m]) => [`fleet/${path.replace("/src/", "").replace(/\.tsx?$/, "")}`, m])),
};

export function shareModules(): void {
  const shared = Object.fromEntries(Object.entries(modules).map(([name, m]) => [name, { ...m, __esModule: true }]));
  (globalThis as { __fleet?: unknown }).__fleet = shared;
}

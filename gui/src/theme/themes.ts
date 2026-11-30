import type { Ansi, ThemeSpec } from "./types";

// Palettes are the schemes' own published values. Order within a family is
// dark to light; families are ordered in FAMILIES.

const ansi = (s: string): Ansi => s.trim().split(/\s+/) as unknown as Ansi;

export const DEFAULT_DARK = "graphite-dimmed";
export const DEFAULT_LIGHT = "daylight";

export const THEMES: readonly ThemeSpec[] = [
  // ---- Fleet's own ---------------------------------------------------------
  {
    id: "graphite-dimmed", name: "Graphite Dimmed", description: "Cool gray & muted green", family: "Fleet", dark: true,
    bg: "#1c1d1f", panel: "#212224", card: "#27282a", border: "#37393b", fg: "#c9cac4", muted: "#979891", accent: "#a3b8ab",
    red: "#d98a82", orange: "#d3a17a", yellow: "#d3bf86", green: "#7fc79b", cyan: "#86bfc0", blue: "#8aaed1", purple: "#b39bd0", pink: "#cf9ab8",
  },
  {
    id: "graphite", name: "Graphite", description: "Cool gray & green", family: "Fleet", dark: true,
    bg: "#18191b", panel: "#1e1f21", card: "#25272a", border: "#383b3e", fg: "#ecedea", muted: "#a3a6a6", accent: "#b5d5c5",
    red: "#ef8e84", orange: "#e8b07f", yellow: "#e8d08c", green: "#78d6a0", cyan: "#83d2d2", blue: "#8dbdec", purple: "#c0a3ea", pink: "#e8a3c8",
  },
  {
    id: "midnight", name: "Midnight", description: "Charcoal & warm amber", family: "Fleet", dark: true,
    bg: "#191817", panel: "#1f1e1c", card: "#282624", border: "#3b3835", fg: "#f1eee9", muted: "#aaa49b", accent: "#e2b06a",
    red: "#ec8b7c", orange: "#e8a866", yellow: "#e9cd7f", green: "#9ccb86", cyan: "#86c9bd", blue: "#8fb4dd", purple: "#bfa0d8", pink: "#dd9cba",
  },
  {
    id: "midnight-dimmed", name: "Midnight Dimmed", description: "Charcoal & muted amber", family: "Fleet", dark: true,
    bg: "#1c1b1a", panel: "#21201e", card: "#292725", border: "#393633", fg: "#c9c4bc", muted: "#97918a", accent: "#cfa46b",
    red: "#d2877b", orange: "#cd9c6a", yellow: "#cdb777", green: "#8fb57d", cyan: "#7fb3aa", blue: "#86a3c4", purple: "#a992bd", pink: "#c08fa7",
  },
  {
    id: "fleet", name: "Fleet", description: "The terminal look: cyan & magenta", family: "Fleet", dark: true,
    bg: "#121214", panel: "#17171b", card: "#1e1e24", border: "#3a3a52", fg: "#d0d0d0", muted: "#8a8a8a", accent: "#d75fd7",
    red: "#ff5f5f", orange: "#ffaf00", yellow: "#ffff5f", green: "#00d787", cyan: "#00afff", blue: "#5f87ff", purple: "#875fff", pink: "#ff87ff",
  },
  {
    id: "daylight", name: "Daylight", description: "White & blue", family: "Fleet", dark: false,
    bg: "#f6f7fc", panel: "#ecf0fa", card: "#ffffff", border: "#d3daec", fg: "#1f2437", muted: "#5b6480", accent: "#4557c0",
    red: "#c23a3a", orange: "#b9641b", yellow: "#96720b", green: "#1f8a53", cyan: "#14808f", blue: "#2f63d0", purple: "#7846c4", pink: "#b83c85",
  },
  {
    id: "sand", name: "Sand", description: "Warm neutrals & brown", family: "Fleet", dark: false,
    bg: "#f9f4ec", panel: "#f1e8de", card: "#fffdf9", border: "#ddd0c0", fg: "#352c25", muted: "#74665a", accent: "#9a4d30",
    red: "#b23a2e", orange: "#b0601d", yellow: "#8d6a12", green: "#5a7a2b", cyan: "#2f7d74", blue: "#39689c", purple: "#7a4f93", pink: "#a8476f",
  },

  // ---- Gruvbox -------------------------------------------------------------
  ...(() => {
    const dark = {
      family: "Gruvbox", dark: true, border: "#504945", fg: "#ebdbb2", muted: "#a89984", accent: "#fe8019",
      red: "#fb4934", orange: "#fe8019", yellow: "#fabd2f", green: "#b8bb26", cyan: "#8ec07c", blue: "#83a598", purple: "#b16286", pink: "#d3869b",
    };
    const light = {
      family: "Gruvbox", dark: false, border: "#d5c4a1", fg: "#3c3836", muted: "#7c6f64", accent: "#af3a03",
      red: "#9d0006", orange: "#af3a03", yellow: "#b57614", green: "#79740e", cyan: "#427b58", blue: "#076678", purple: "#8f3f71", pink: "#b16286",
    };
    const darkAnsi = (bg: string, red = "#cc241d", brightRed = "#fb4934") => ansi(`${bg} ${red} #98971a #d79921 #458588 #b16286 #689d6a #a89984 #928374 ${brightRed} #b8bb26 #fabd2f #83a598 #d3869b #8ec07c #ebdbb2`);
    const lightAnsi = (bg: string) => ansi(`${bg} #cc241d #98971a #d79921 #458588 #b16286 #689d6a #7c6f64 #928374 #9d0006 #79740e #b57614 #076678 #8f3f71 #427b58 #3c3836`);
    return [
      { id: "gruvbox-dark-hard", name: "Gruvbox Dark Hard", description: "Higher contrast, warm gray & orange", ...dark, bg: "#1d2021", panel: "#222425", card: "#282828", ansi: darkAnsi("#1d2021") },
      { id: "gruvbox-dark", name: "Gruvbox Dark Medium", description: "Default contrast, warm gray & orange", ...dark, bg: "#282828", panel: "#2e2c2b", card: "#32302f", ansi: darkAnsi("#282828") },
      // Pinker reds: the palette's own are harsh on this background, and dim.
      { id: "gruvbox-dark-soft", name: "Gruvbox Dark Soft", description: "Lower contrast, warm gray & orange", ...dark, bg: "#32302f", panel: "#383533", card: "#3c3836", border: "#5a524c", ansi: darkAnsi("#32302f", "#e2686f", "#f7858b") },
      { id: "gruvbox-light-hard", name: "Gruvbox Light Hard", description: "Higher contrast, warm cream & orange", ...light, bg: "#f9f5d7", panel: "#f6efcb", card: "#fdfae6", ansi: lightAnsi("#f9f5d7") },
      { id: "gruvbox-light", name: "Gruvbox Light Medium", description: "Default contrast, warm cream & orange", ...light, bg: "#fbf1c7", panel: "#f2e5bc", card: "#fdf6d8", ansi: lightAnsi("#fbf1c7") },
      { id: "gruvbox-light-soft", name: "Gruvbox Light Soft", description: "Lower contrast, warm cream & orange", ...light, bg: "#f2e5bc", panel: "#ebdbb2", card: "#f7edcb", border: "#cdbb96", ansi: lightAnsi("#f2e5bc") },
    ] satisfies ThemeSpec[];
  })(),

  // ---- Catppuccin ----------------------------------------------------------
  {
    id: "catppuccin-mocha", name: "Catppuccin Mocha", description: "Deep plum & mauve", family: "Catppuccin", dark: true,
    bg: "#1e1e2e", panel: "#181825", card: "#28283d", border: "#45475a", fg: "#cdd6f4", muted: "#a6adc8", accent: "#cba6f7",
    red: "#f38ba8", orange: "#fab387", yellow: "#f9e2af", green: "#a6e3a1", cyan: "#94e2d5", blue: "#89b4fa", purple: "#cba6f7", pink: "#f5c2e7",
    ansi: ansi("#45475a #f38ba8 #a6e3a1 #f9e2af #89b4fa #f5c2e7 #94e2d5 #bac2de #585b70 #f38ba8 #a6e3a1 #f9e2af #89b4fa #f5c2e7 #94e2d5 #a6adc8"),
    cursor: "#f5e0dc",
  },
  {
    id: "catppuccin-macchiato", name: "Catppuccin Macchiato", description: "Muted plum & mauve", family: "Catppuccin", dark: true,
    bg: "#24273a", panel: "#1e2030", card: "#2e3248", border: "#494d64", fg: "#cad3f5", muted: "#a5adcb", accent: "#c6a0f6",
    red: "#ed8796", orange: "#f5a97f", yellow: "#eed49f", green: "#a6da95", cyan: "#8bd5ca", blue: "#8aadf4", purple: "#c6a0f6", pink: "#f5bde6",
    ansi: ansi("#494d64 #ed8796 #a6da95 #eed49f #8aadf4 #f5bde6 #8bd5ca #b8c0e0 #5b6078 #ed8796 #a6da95 #eed49f #8aadf4 #f5bde6 #8bd5ca #a5adcb"),
    cursor: "#f4dbd6",
  },
  {
    id: "catppuccin-frappe", name: "Catppuccin Frappé", description: "Soft slate & mauve", family: "Catppuccin", dark: true,
    bg: "#303446", panel: "#292c3c", card: "#3a3f54", border: "#51576d", fg: "#c6d0f5", muted: "#a5adce", accent: "#ca9ee6",
    red: "#e78284", orange: "#ef9f76", yellow: "#e5c890", green: "#a6d189", cyan: "#81c8be", blue: "#8caaee", purple: "#ca9ee6", pink: "#f4b8e4",
    ansi: ansi("#51576d #e78284 #a6d189 #e5c890 #8caaee #f4b8e4 #81c8be #b5bfe2 #626880 #e78284 #a6d189 #e5c890 #8caaee #f4b8e4 #81c8be #a5adce"),
    cursor: "#f2d5cf",
  },
  {
    id: "catppuccin-latte", name: "Catppuccin Latte", description: "Pale gray & mauve", family: "Catppuccin", dark: false,
    bg: "#eff1f5", panel: "#e6e9ef", card: "#f9fafc", border: "#ccd0da", fg: "#4c4f69", muted: "#6c6f85", accent: "#8839ef",
    red: "#d20f39", orange: "#fe640b", yellow: "#df8e1d", green: "#40a02b", cyan: "#179299", blue: "#1e66f5", purple: "#8839ef", pink: "#ea76cb",
    ansi: ansi("#5c5f77 #d20f39 #40a02b #df8e1d #1e66f5 #ea76cb #179299 #acb0be #6c6f85 #d20f39 #40a02b #df8e1d #1e66f5 #ea76cb #179299 #bcc0cc"),
    cursor: "#dc8a78",
  },

  // ---- Tokyo Night ---------------------------------------------------------
  {
    id: "tokyo-night", name: "Tokyo Night", description: "Ink blue & neon", family: "Tokyo Night", dark: true,
    bg: "#1a1b26", panel: "#16161e", card: "#222436", border: "#3b4261", fg: "#c0caf5", muted: "#8089b3", accent: "#7aa2f7",
    red: "#f7768e", orange: "#ff9e64", yellow: "#e0af68", green: "#9ece6a", cyan: "#7dcfff", blue: "#7aa2f7", purple: "#bb9af7", pink: "#ff75a0",
    ansi: ansi("#15161e #f7768e #9ece6a #e0af68 #7aa2f7 #bb9af7 #7dcfff #a9b1d6 #414868 #f7768e #9ece6a #e0af68 #7aa2f7 #bb9af7 #7dcfff #c0caf5"),
  },
  {
    id: "tokyo-night-storm", name: "Tokyo Night Storm", description: "Storm blue & neon", family: "Tokyo Night", dark: true,
    bg: "#24283b", panel: "#1f2335", card: "#2c314a", border: "#414868", fg: "#c0caf5", muted: "#8a92bd", accent: "#7aa2f7",
    red: "#f7768e", orange: "#ff9e64", yellow: "#e0af68", green: "#9ece6a", cyan: "#7dcfff", blue: "#7aa2f7", purple: "#bb9af7", pink: "#ff75a0",
    ansi: ansi("#1d202f #f7768e #9ece6a #e0af68 #7aa2f7 #bb9af7 #7dcfff #a9b1d6 #414868 #f7768e #9ece6a #e0af68 #7aa2f7 #bb9af7 #7dcfff #c0caf5"),
  },
  {
    id: "tokyo-night-moon", name: "Tokyo Night Moon", description: "Violet night & neon", family: "Tokyo Night", dark: true,
    bg: "#222436", panel: "#1e2030", card: "#2b2e45", border: "#3b4261", fg: "#c8d3f5", muted: "#8a91bd", accent: "#82aaff",
    red: "#ff757f", orange: "#ff966c", yellow: "#ffc777", green: "#c3e88d", cyan: "#86e1fc", blue: "#82aaff", purple: "#c099ff", pink: "#fca7ea",
    ansi: ansi("#1b1d2b #ff757f #c3e88d #ffc777 #82aaff #c099ff #86e1fc #828bb8 #444a73 #ff757f #c3e88d #ffc777 #82aaff #c099ff #86e1fc #c8d3f5"),
  },
  {
    id: "tokyo-night-day", name: "Tokyo Night Day", description: "Pale steel & blue", family: "Tokyo Night", dark: false,
    bg: "#e1e2e7", panel: "#d6d8df", card: "#eceded", border: "#b7bbcc", fg: "#3760bf", muted: "#6172b0", accent: "#2e7de9",
    red: "#f52a65", orange: "#b15c00", yellow: "#8c6c3e", green: "#587539", cyan: "#007197", blue: "#2e7de9", purple: "#9854f1", pink: "#d20065",
    ansi: ansi("#b4b5b9 #f52a65 #587539 #8c6c3e #2e7de9 #9854f1 #007197 #6172b0 #a1a6c5 #f52a65 #587539 #8c6c3e #2e7de9 #9854f1 #007197 #3760bf"),
  },

  // ---- Solarized -----------------------------------------------------------
  {
    id: "solarized-dark", name: "Solarized Dark", description: "Deep teal & blue", family: "Solarized", dark: true,
    bg: "#002b36", panel: "#073642", card: "#0b3d4a", border: "#1f5563", fg: "#b3c0c0", muted: "#839496", accent: "#6ab0e3",
    red: "#dc322f", orange: "#cb4b16", yellow: "#b58900", green: "#859900", cyan: "#2aa198", blue: "#268bd2", purple: "#6c71c4", pink: "#d33682",
    ansi: ansi("#073642 #dc322f #859900 #b58900 #268bd2 #d33682 #2aa198 #eee8d5 #586e75 #cb4b16 #859900 #657b83 #839496 #6c71c4 #93a1a1 #fdf6e3"),
    termFg: "#93a1a1",
  },
  {
    id: "solarized-light", name: "Solarized Light", description: "Cream & blue", family: "Solarized", dark: false,
    bg: "#fdf6e3", panel: "#f5ecd7", card: "#fffbef", border: "#ded5bd", fg: "#2f4c57", muted: "#657b83", accent: "#1f75b1",
    red: "#dc322f", orange: "#cb4b16", yellow: "#b58900", green: "#859900", cyan: "#2aa198", blue: "#268bd2", purple: "#6c71c4", pink: "#d33682",
    ansi: ansi("#073642 #dc322f #859900 #b58900 #268bd2 #d33682 #2aa198 #93a1a1 #002b36 #cb4b16 #586e75 #657b83 #839496 #6c71c4 #93a1a1 #586e75"),
    termFg: "#586e75",
  },

  // ---- Everforest ----------------------------------------------------------
  {
    id: "everforest-dark", name: "Everforest Dark", description: "Forest gray & sage", family: "Everforest", dark: true,
    bg: "#2d353b", panel: "#272e33", card: "#343f44", border: "#4f585e", fg: "#d3c6aa", muted: "#9da9a0", accent: "#a7c080",
    red: "#e67e80", orange: "#e69875", yellow: "#dbbc7f", green: "#a7c080", cyan: "#83c092", blue: "#7fbbb3", purple: "#d699b6", pink: "#e0a5c0",
    ansi: ansi("#343f44 #e67e80 #a7c080 #dbbc7f #7fbbb3 #d699b6 #83c092 #d3c6aa #859289 #e67e80 #a7c080 #dbbc7f #7fbbb3 #d699b6 #83c092 #d3c6aa"),
  },
  {
    id: "everforest-light", name: "Everforest Light", description: "Parchment & sage", family: "Everforest", dark: false,
    bg: "#fdf6e3", panel: "#f4f0d9", card: "#fffbef", border: "#e0dcc7", fg: "#5c6a72", muted: "#829181", accent: "#6f8500",
    red: "#f85552", orange: "#f57d26", yellow: "#dfa000", green: "#8da101", cyan: "#35a77c", blue: "#3a94c5", purple: "#df69ba", pink: "#d6589f",
    ansi: ansi("#5c6a72 #f85552 #8da101 #dfa000 #3a94c5 #df69ba #35a77c #dfddc8 #939f91 #f85552 #8da101 #dfa000 #3a94c5 #df69ba #35a77c #5c6a72"),
  },

  // ---- Rosé Pine -----------------------------------------------------------
  {
    id: "rose-pine", name: "Rosé Pine", description: "Soho night & rose", family: "Rosé Pine", dark: true,
    bg: "#191724", panel: "#16141f", card: "#211f30", border: "#403d52", fg: "#e0def4", muted: "#908caa", accent: "#ebbcba",
    red: "#eb6f92", orange: "#f0a58f", yellow: "#f6c177", green: "#5da0b8", cyan: "#9ccfd8", blue: "#3e8fb0", purple: "#c4a7e7", pink: "#ebbcba",
    ansi: ansi("#26233a #eb6f92 #31748f #f6c177 #9ccfd8 #c4a7e7 #ebbcba #e0def4 #6e6a86 #eb6f92 #31748f #f6c177 #9ccfd8 #c4a7e7 #ebbcba #e0def4"),
  },
  {
    id: "rose-pine-moon", name: "Rosé Pine Moon", description: "Moonlit plum & rose", family: "Rosé Pine", dark: true,
    bg: "#232136", panel: "#1f1d30", card: "#2c2943", border: "#44415a", fg: "#e0def4", muted: "#908caa", accent: "#ea9a97",
    red: "#eb6f92", orange: "#f0a58f", yellow: "#f6c177", green: "#5fa9c2", cyan: "#9ccfd8", blue: "#3e8fb0", purple: "#c4a7e7", pink: "#ea9a97",
    ansi: ansi("#393552 #eb6f92 #3e8fb0 #f6c177 #9ccfd8 #c4a7e7 #ea9a97 #e0def4 #6e6a86 #eb6f92 #3e8fb0 #f6c177 #9ccfd8 #c4a7e7 #ea9a97 #e0def4"),
  },
  {
    id: "rose-pine-dawn", name: "Rosé Pine Dawn", description: "Pale linen & rose", family: "Rosé Pine", dark: false,
    bg: "#faf4ed", panel: "#f2e9e1", card: "#fffaf3", border: "#dfdad9", fg: "#575279", muted: "#797593", accent: "#b4637a",
    red: "#b4637a", orange: "#d7827e", yellow: "#ea9d34", green: "#286983", cyan: "#56949f", blue: "#286983", purple: "#907aa9", pink: "#d7827e",
    ansi: ansi("#f2e9e1 #b4637a #286983 #ea9d34 #56949f #907aa9 #d7827e #575279 #9893a5 #b4637a #286983 #ea9d34 #56949f #907aa9 #d7827e #575279"),
  },

  // ---- Kanagawa ------------------------------------------------------------
  {
    id: "kanagawa-wave", name: "Kanagawa Wave", description: "Indigo ink & gold", family: "Kanagawa", dark: true,
    bg: "#1f1f28", panel: "#1a1a22", card: "#2a2a37", border: "#42424f", fg: "#dcd7ba", muted: "#938aa9", accent: "#7e9cd8",
    red: "#e46876", orange: "#ffa066", yellow: "#e6c384", green: "#98bb6c", cyan: "#7aa89f", blue: "#7e9cd8", purple: "#957fb8", pink: "#d27e99",
    ansi: ansi("#16161d #c34043 #76946a #c0a36e #7e9cd8 #957fb8 #6a9589 #c8c093 #727169 #e82424 #98bb6c #e6c384 #7fb4ca #938aa9 #7aa89f #dcd7ba"),
  },
  {
    id: "kanagawa-dragon", name: "Kanagawa Dragon", description: "Charcoal & faded ink", family: "Kanagawa", dark: true,
    bg: "#181616", panel: "#12120f", card: "#232120", border: "#393836", fg: "#c5c9c5", muted: "#8d8f88", accent: "#8ba4b0",
    red: "#c4746e", orange: "#b6927b", yellow: "#c4b28a", green: "#8a9a7b", cyan: "#8ea4a2", blue: "#8ba4b0", purple: "#8992a7", pink: "#a292a3",
    ansi: ansi("#0d0c0c #c4746e #8a9a7b #c4b28a #8ba4b0 #a292a3 #8ea4a2 #c8c093 #a6a69c #e46876 #87a987 #e6c384 #7fb4ca #938aa9 #7aa89f #c5c9c5"),
  },
  {
    id: "kanagawa-lotus", name: "Kanagawa Lotus", description: "Rice paper & indigo", family: "Kanagawa", dark: false,
    bg: "#f2ecbc", panel: "#e7dba0", card: "#f8f3d2", border: "#d0c48e", fg: "#545464", muted: "#716e61", accent: "#4d699b",
    red: "#c84053", orange: "#cc6d00", yellow: "#836f4a", green: "#6f894e", cyan: "#597b75", blue: "#4d699b", purple: "#624c83", pink: "#b35b79",
    ansi: ansi("#1f1f28 #c84053 #6f894e #77713f #4d699b #b35b79 #597b75 #545464 #8a8980 #d7474b #6e915f #836f4a #6693bf #624c83 #5e857a #43436c"),
  },

  // ---- Nord ----------------------------------------------------------------
  {
    id: "nord", name: "Nord", description: "Arctic blue-gray & frost", family: "Nord", dark: true,
    bg: "#2e3440", panel: "#2a303b", card: "#3b4252", border: "#4c566a", fg: "#e5e9f0", muted: "#a7b1c2", accent: "#88c0d0",
    red: "#bf616a", orange: "#d08770", yellow: "#ebcb8b", green: "#a3be8c", cyan: "#8fbcbb", blue: "#81a1c1", purple: "#b48ead", pink: "#c895bf",
    ansi: ansi("#3b4252 #bf616a #a3be8c #ebcb8b #81a1c1 #b48ead #88c0d0 #e5e9f0 #4c566a #bf616a #a3be8c #ebcb8b #81a1c1 #b48ead #8fbcbb #eceff4"),
  },
  {
    id: "nord-light", name: "Nord Light", description: "Snow storm & frost", family: "Nord", dark: false,
    bg: "#eceff4", panel: "#e5e9f0", card: "#f8fafc", border: "#cfd6e2", fg: "#2e3440", muted: "#5b667c", accent: "#3f6d9e",
    red: "#b4434d", orange: "#b5603f", yellow: "#9a7420", green: "#5d7f43", cyan: "#3f7f85", blue: "#4a6f99", purple: "#8b5f86", pink: "#a55a96",
  },

  // ---- Dracula -------------------------------------------------------------
  {
    id: "dracula", name: "Dracula", description: "Midnight purple & pink", family: "Dracula", dark: true,
    bg: "#282a36", panel: "#21222c", card: "#343746", border: "#4b4f66", fg: "#f8f8f2", muted: "#a4aaca", accent: "#bd93f9",
    red: "#ff5555", orange: "#ffb86c", yellow: "#f1fa8c", green: "#50fa7b", cyan: "#8be9fd", blue: "#6f8bda", purple: "#bd93f9", pink: "#ff79c6",
    ansi: ansi("#21222c #ff5555 #50fa7b #f1fa8c #bd93f9 #ff79c6 #8be9fd #f8f8f2 #6272a4 #ff6e6e #69ff94 #ffffa5 #d6acff #ff92df #a4ffff #ffffff"),
  },
  {
    id: "alucard", name: "Alucard", description: "Dracula by day", family: "Dracula", dark: false,
    bg: "#fffbeb", panel: "#f4efdc", card: "#fffef7", border: "#dcd6c0", fg: "#1f1f1f", muted: "#6c664b", accent: "#644ac9",
    red: "#cb3a2a", orange: "#a34d14", yellow: "#846e15", green: "#14710a", cyan: "#036a96", blue: "#3f5bb5", purple: "#644ac9", pink: "#a3144d",
  },

  // ---- One -----------------------------------------------------------------
  {
    id: "one-dark", name: "One Dark", description: "Atom slate & blue", family: "One", dark: true,
    bg: "#282c34", panel: "#21252b", card: "#2f343e", border: "#424855", fg: "#c8ccd4", muted: "#8b92a1", accent: "#61afef",
    red: "#e06c75", orange: "#d19a66", yellow: "#e5c07b", green: "#98c379", cyan: "#56b6c2", blue: "#61afef", purple: "#c678dd", pink: "#e286c0",
    ansi: ansi("#282c34 #e06c75 #98c379 #e5c07b #61afef #c678dd #56b6c2 #abb2bf #5c6370 #e06c75 #98c379 #e5c07b #61afef #c678dd #56b6c2 #ffffff"),
  },
  {
    id: "one-dark-pro", name: "One Dark Darker", description: "Near-black slate & blue", family: "One", dark: true,
    bg: "#1e2127", panel: "#191c21", card: "#252931", border: "#3a404b", fg: "#c8ccd4", muted: "#868d9b", accent: "#61afef",
    red: "#e06c75", orange: "#d19a66", yellow: "#e5c07b", green: "#98c379", cyan: "#56b6c2", blue: "#61afef", purple: "#c678dd", pink: "#e286c0",
  },
  {
    id: "one-light", name: "One Light", description: "Clean white & blue", family: "One", dark: false,
    bg: "#fafafa", panel: "#f0f0f1", card: "#ffffff", border: "#dadadd", fg: "#383a42", muted: "#6f727c", accent: "#4078f2",
    red: "#e45649", orange: "#986801", yellow: "#b07d00", green: "#50a14f", cyan: "#0184bc", blue: "#4078f2", purple: "#a626a4", pink: "#c2388c",
    ansi: ansi("#383a42 #e45649 #50a14f #c18401 #4078f2 #a626a4 #0184bc #a0a1a7 #696c77 #e45649 #50a14f #c18401 #4078f2 #a626a4 #0184bc #383a42"),
  },

  // ---- GitHub --------------------------------------------------------------
  {
    id: "github-dark", name: "GitHub Dark", description: "Near black & blue", family: "GitHub", dark: true,
    bg: "#0d1117", panel: "#010409", card: "#151b23", border: "#30363d", fg: "#e6edf3", muted: "#8d96a0", accent: "#4493f8",
    red: "#ff7b72", orange: "#f0883e", yellow: "#d29922", green: "#3fb950", cyan: "#39c5cf", blue: "#58a6ff", purple: "#bc8cff", pink: "#f778ba",
    ansi: ansi("#484f58 #ff7b72 #3fb950 #d29922 #58a6ff #bc8cff #39c5cf #b1bac4 #6e7681 #ffa198 #56d364 #e3b341 #79c0ff #d2a8ff #56d4dd #ffffff"),
  },
  {
    id: "github-dimmed", name: "GitHub Dimmed", description: "Soft slate & blue", family: "GitHub", dark: true,
    bg: "#22272e", panel: "#1c2128", card: "#2d333b", border: "#444c56", fg: "#adbac7", muted: "#848f9a", accent: "#539bf5",
    red: "#f47067", orange: "#e0823d", yellow: "#c69026", green: "#57ab5a", cyan: "#39c5cf", blue: "#539bf5", purple: "#b083f0", pink: "#e275ad",
    ansi: ansi("#545d68 #f47067 #57ab5a #c69026 #539bf5 #b083f0 #39c5cf #909dab #636e7b #ff938a #6bc46d #daaa3f #6cb6ff #dcbdfb #56d4dd #cdd9e5"),
  },
  {
    id: "github-light", name: "GitHub Light", description: "White & blue", family: "GitHub", dark: false,
    bg: "#ffffff", panel: "#f6f8fa", card: "#ffffff", border: "#d1d9e0", fg: "#1f2328", muted: "#59636e", accent: "#0969da",
    red: "#cf222e", orange: "#bc4c00", yellow: "#9a6700", green: "#1a7f37", cyan: "#1b7c83", blue: "#0969da", purple: "#8250df", pink: "#bf3989",
    ansi: ansi("#24292f #cf222e #116329 #4d2d00 #0969da #8250df #1b7c83 #6e7781 #57606a #a40e26 #1a7f37 #633c01 #218bff #a475f9 #3192aa #8c959f"),
  },

  // ---- Ayu -----------------------------------------------------------------
  {
    id: "ayu-dark", name: "Ayu Dark", description: "Black & amber", family: "Ayu", dark: true,
    bg: "#0d1017", panel: "#0b0e14", card: "#161a24", border: "#2b313d", fg: "#bfbdb6", muted: "#7d838f", accent: "#e6b450",
    red: "#f07178", orange: "#ff8f40", yellow: "#ffb454", green: "#aad94c", cyan: "#95e6cb", blue: "#59c2ff", purple: "#d2a6ff", pink: "#f29bc6",
  },
  {
    id: "ayu-mirage", name: "Ayu Mirage", description: "Dusk blue & gold", family: "Ayu", dark: true,
    bg: "#1f2430", panel: "#1a1f29", card: "#282e3b", border: "#3d4554", fg: "#cccac2", muted: "#8a919f", accent: "#ffcc66",
    red: "#f28779", orange: "#ffad66", yellow: "#ffd173", green: "#d5ff80", cyan: "#95e6cb", blue: "#73d0ff", purple: "#dfbfff", pink: "#f29eb4",
  },
  {
    id: "ayu-light", name: "Ayu Light", description: "Paper white & orange", family: "Ayu", dark: false,
    bg: "#fcfcfc", panel: "#f3f4f5", card: "#ffffff", border: "#dcdfe3", fg: "#5c6166", muted: "#7c8389", accent: "#d9811c",
    red: "#e65050", orange: "#e07a2e", yellow: "#c68a1e", green: "#6c9a00", cyan: "#34a284", blue: "#3591c9", purple: "#9467c4", pink: "#d15f95",
  },

  // ---- Monokai -------------------------------------------------------------
  {
    id: "monokai", name: "Monokai", description: "Olive black & neon", family: "Monokai", dark: true,
    bg: "#272822", panel: "#1f201b", card: "#32332b", border: "#49483e", fg: "#f8f8f2", muted: "#a59f85", accent: "#a6e22e",
    red: "#f92672", orange: "#fd971f", yellow: "#e6db74", green: "#a6e22e", cyan: "#66d9ef", blue: "#66a9ef", purple: "#ae81ff", pink: "#ff6ab0",
  },
  {
    id: "monokai-pro", name: "Monokai Pro", description: "Warm graphite & candy", family: "Monokai", dark: true,
    bg: "#2d2a2e", panel: "#221f22", card: "#383539", border: "#504c51", fg: "#fcfcfa", muted: "#a6a2a7", accent: "#ffd866",
    red: "#ff6188", orange: "#fc9867", yellow: "#ffd866", green: "#a9dc76", cyan: "#78dce8", blue: "#7bb8f0", purple: "#ab9df2", pink: "#ff8fb0",
  },

  // ---- Material ------------------------------------------------------------
  {
    id: "material-ocean", name: "Material Ocean", description: "Abyss & aqua", family: "Material", dark: true,
    bg: "#0f111a", panel: "#0b0d14", card: "#1a1c25", border: "#2f3344", fg: "#babed8", muted: "#7f86a6", accent: "#84ffff",
    red: "#f07178", orange: "#f78c6c", yellow: "#ffcb6b", green: "#c3e88d", cyan: "#89ddff", blue: "#82aaff", purple: "#c792ea", pink: "#ff9cac",
  },
  {
    id: "palenight", name: "Palenight", description: "Twilight purple", family: "Material", dark: true,
    bg: "#292d3e", panel: "#242837", card: "#32374c", border: "#4a5070", fg: "#c8cde8", muted: "#8f96bd", accent: "#c792ea",
    red: "#f07178", orange: "#f78c6c", yellow: "#ffcb6b", green: "#c3e88d", cyan: "#89ddff", blue: "#82aaff", purple: "#c792ea", pink: "#ff9cac",
  },
  {
    id: "material-lighter", name: "Material Lighter", description: "Airy white & teal", family: "Material", dark: false,
    bg: "#fafafa", panel: "#f1f3f4", card: "#ffffff", border: "#d9dee1", fg: "#3f5560", muted: "#6b7f89", accent: "#00897b",
    red: "#e53935", orange: "#e2683c", yellow: "#c98a0a", green: "#5f9a3c", cyan: "#1f93a8", blue: "#4d74d6", purple: "#7c4dff", pink: "#d64f80",
  },

  // ---- Others --------------------------------------------------------------
  {
    id: "night-owl", name: "Night Owl", description: "Deep navy & teal", family: "More", dark: true,
    bg: "#011627", panel: "#010e1a", card: "#0b253a", border: "#1d3b53", fg: "#d6deeb", muted: "#7c8fa3", accent: "#7fdbca",
    red: "#ef5350", orange: "#f78c6c", yellow: "#ecc48d", green: "#addb67", cyan: "#7fdbca", blue: "#82aaff", purple: "#c792ea", pink: "#ff5874",
  },
  {
    id: "light-owl", name: "Light Owl", description: "Porcelain & indigo", family: "More", dark: false,
    bg: "#fbfbfb", panel: "#f0f0f0", card: "#ffffff", border: "#d9d9d9", fg: "#403f53", muted: "#6f7a8a", accent: "#4876d6",
    red: "#de3d3b", orange: "#aa5a0a", yellow: "#b08800", green: "#08916a", cyan: "#0c969b", blue: "#288ed7", purple: "#994cc3", pink: "#d6438a",
  },
  {
    id: "synthwave-84", name: "Synthwave '84", description: "Neon dusk", family: "More", dark: true,
    bg: "#262335", panel: "#1f1c2b", card: "#322d47", border: "#4a4466", fg: "#f4eefb", muted: "#a69cc4", accent: "#ff7edb",
    red: "#fe4450", orange: "#f97e72", yellow: "#fede5d", green: "#72f1b8", cyan: "#36f9f6", blue: "#03a9f4", purple: "#b893ce", pink: "#ff7edb",
  },
  {
    id: "cobalt2", name: "Cobalt2", description: "Cobalt blue & gold", family: "More", dark: true,
    bg: "#193549", panel: "#15232d", card: "#1f4662", border: "#2f5b78", fg: "#e6f0f7", muted: "#94b3c8", accent: "#ffc600",
    red: "#ff628c", orange: "#ff9d00", yellow: "#ffc600", green: "#3ad900", cyan: "#80fcff", blue: "#0088ff", purple: "#b39bff", pink: "#fb94ff",
  },
  {
    id: "horizon", name: "Horizon", description: "Warm dusk & coral", family: "More", dark: true,
    bg: "#1c1e26", panel: "#16161c", card: "#262833", border: "#3a3d4d", fg: "#d5d8da", muted: "#8f939c", accent: "#e95678",
    red: "#e95678", orange: "#fab795", yellow: "#fac29a", green: "#29d398", cyan: "#59e1e3", blue: "#26bbd9", purple: "#b877db", pink: "#ee64ac",
  },
  {
    id: "nightfox", name: "Nightfox", description: "Navy & soft blue", family: "More", dark: true,
    bg: "#192330", panel: "#131a24", card: "#212e3f", border: "#39506d", fg: "#cdcecf", muted: "#8394a8", accent: "#719cd6",
    red: "#c94f6d", orange: "#f4a261", yellow: "#dbc074", green: "#81b29a", cyan: "#63cdcf", blue: "#719cd6", purple: "#9d79d6", pink: "#d67ad2",
  },
  {
    id: "vesper", name: "Vesper", description: "True black & peach", family: "More", dark: true,
    bg: "#101010", panel: "#0b0b0b", card: "#1a1a1a", border: "#2f2f2f", fg: "#ffffff", muted: "#a0a0a0", accent: "#ffc799",
    red: "#ff8080", orange: "#ffc799", yellow: "#ffdcae", green: "#99ffe4", cyan: "#8fdcd0", blue: "#9cc3f0", purple: "#c7a8f0", pink: "#fbadff",
  },
  {
    id: "poimandres", name: "Poimandres", description: "Blue-black & mint", family: "More", dark: true,
    bg: "#1b1e28", panel: "#171922", card: "#252b37", border: "#3a4152", fg: "#e4f0fb", muted: "#8b95b3", accent: "#5de4c7",
    red: "#d0679d", orange: "#e8b18a", yellow: "#fffac2", green: "#5de4c7", cyan: "#89ddff", blue: "#add7ff", purple: "#a6accd", pink: "#fcc5e9",
  },
  {
    id: "zenburn", name: "Zenburn", description: "Low-contrast & earthy", family: "More", dark: true,
    bg: "#3f3f3f", panel: "#383838", card: "#494949", border: "#5f5f5f", fg: "#dcdccc", muted: "#a6a698", accent: "#f0dfaf",
    red: "#cc9393", orange: "#dfaf8f", yellow: "#f0dfaf", green: "#8fb28f", cyan: "#93e0e3", blue: "#8cd0d3", purple: "#bc9cd0", pink: "#dc8cc3",
  },
  {
    id: "tomorrow-night", name: "Tomorrow Night", description: "Neutral gray & pastel", family: "More", dark: true,
    bg: "#1d1f21", panel: "#191b1d", card: "#282a2e", border: "#3d4045", fg: "#c5c8c6", muted: "#969896", accent: "#81a2be",
    red: "#cc6666", orange: "#de935f", yellow: "#f0c674", green: "#b5bd68", cyan: "#8abeb7", blue: "#81a2be", purple: "#b294bb", pink: "#c990b0",
  },
  {
    id: "oxocarbon", name: "Oxocarbon", description: "Carbon black & magenta", family: "More", dark: true,
    bg: "#161616", panel: "#101010", card: "#262626", border: "#393939", fg: "#f2f4f8", muted: "#a2a9b0", accent: "#78a9ff",
    red: "#ee5396", orange: "#ff832b", yellow: "#fddc69", green: "#42be65", cyan: "#3ddbd9", blue: "#78a9ff", purple: "#be95ff", pink: "#ff7eb6",
  },
  {
    id: "flexoki-dark", name: "Flexoki Dark", description: "Inky black & paper tones", family: "More", dark: true,
    bg: "#100f0f", panel: "#1c1b1a", card: "#282726", border: "#403e3c", fg: "#cecdc3", muted: "#9f9d96", accent: "#4385be",
    red: "#d14d41", orange: "#da702c", yellow: "#d0a215", green: "#879a39", cyan: "#3aa99f", blue: "#4385be", purple: "#8b7ec8", pink: "#ce5d97",
  },
  {
    id: "flexoki-light", name: "Flexoki Light", description: "Paper & ink", family: "More", dark: false,
    bg: "#fffcf0", panel: "#f2f0e5", card: "#fffef8", border: "#dad8ce", fg: "#282726", muted: "#6f6e69", accent: "#205ea6",
    red: "#af3029", orange: "#bc5215", yellow: "#ad8301", green: "#66800b", cyan: "#24837b", blue: "#205ea6", purple: "#5e409d", pink: "#a02f6f",
  },
  {
    id: "high-contrast-dark", name: "High Contrast Dark", description: "Pure black, maximum contrast", family: "Accessible", dark: true,
    bg: "#000000", panel: "#000000", card: "#0a0a0a", border: "#8f8f8f", fg: "#ffffff", muted: "#d6d6d6", accent: "#ffd60a",
    red: "#ff6b6b", orange: "#ffb020", yellow: "#ffe94a", green: "#3ef07f", cyan: "#4af0ff", blue: "#7cb5ff", purple: "#d0a2ff", pink: "#ff9ae0",
  },
  {
    id: "high-contrast-light", name: "High Contrast Light", description: "Pure white, maximum contrast", family: "Accessible", dark: false,
    bg: "#ffffff", panel: "#ffffff", card: "#ffffff", border: "#5a5a5a", fg: "#000000", muted: "#2e2e2e", accent: "#0033b8",
    red: "#a30000", orange: "#8a3c00", yellow: "#6b5200", green: "#005c1f", cyan: "#005566", blue: "#0033b8", purple: "#5a0099", pink: "#8f0060",
  },
];

export const FAMILIES: readonly string[] = [...new Set(THEMES.map((t) => t.family))];

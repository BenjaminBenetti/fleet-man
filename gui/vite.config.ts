import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

export default defineConfig({
  plugins: [react()],
  base: "./",
  build: {
    outDir: "dist/renderer",
    emptyOutDir: true,
    target: "chrome140",
    chunkSizeWarningLimit: 4000,
    rollupOptions: { input: { index: "index.html", popout: "popout.html" } },
  },
});

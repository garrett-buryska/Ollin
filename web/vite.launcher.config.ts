import { defineConfig } from "vite";

export default defineConfig({
  build: {
    emptyOutDir: false,
    lib: {
      entry: "src/launcher/index.ts",
      name: "OllinAppLauncher",
      formats: ["iife"],
      fileName: () => "launcher.js",
    },
    rollupOptions: {
      output: {
        inlineDynamicImports: true,
      },
    },
  },
});

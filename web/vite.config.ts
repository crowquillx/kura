/// <reference types="vitest/config" />
import { writeFileSync } from "node:fs";
import { resolve } from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

// The Go build embeds web/dist and needs the directory to hold at least one
// file in a checkout without a UI build. Vite empties dist, so the
// placeholder is written back after every build.
function keepPlaceholder(): Plugin {
  return {
    name: "kura-keep-placeholder",
    apply: "build",
    closeBundle() {
      writeFileSync(
        resolve(import.meta.dirname, "dist/.placeholder"),
        "The web interface build is written here by `make web`.\n" +
          "This file keeps the directory present so that the Go embed compiles without a build.\n",
      );
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), keepPlaceholder()],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    // The server's CSP is script-src 'self': everything must be an external
    // file. No inlined assets as data: scripts, no inline module preload.
    assetsInlineLimit: 0,
    cssCodeSplit: false,
    modulePreload: { polyfill: false },
    sourcemap: false,
    target: "es2022",
  },
  server: {
    port: 5173,
    proxy: {
      "/api": { target: process.env.KURA_API ?? "http://127.0.0.1:8484", changeOrigin: false },
    },
  },
  test: {
    globals: true,
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
    css: false,
    // Tests wait on events, not for a time. The limit only ends a test that
    // hangs: on a busy machine a long form test takes more than the default
    // of 5 s, and one that is cut off goes on typing into the next.
    testTimeout: 60_000,
  },
});

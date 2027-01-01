import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";

export default defineConfig({
  base: "/",
  plugins: [svelte()],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2022",
  },
  server: {
    port: 5173,
    // The shared header/footer lives in apps/shared, outside this package.
    fs: { allow: [".", "../shared"] },
    proxy: {
      // Run `npm run dev` in apps/docs for live /docs/ pages.
      "/docs": {
        target: "http://127.0.0.1:4321",
        changeOrigin: true,
        ws: true,
      },
      "/downloads": {
        target: "http://127.0.0.1:8787",
        changeOrigin: true,
      },
      "/v1": {
        target: "http://127.0.0.1:8787",
        changeOrigin: true,
        ws: true,
      },
      "/auth": {
        target: "http://127.0.0.1:8787",
        changeOrigin: true,
      },
      "/pair": {
        target: "http://127.0.0.1:8787",
        changeOrigin: true,
      },
      "/clip": {
        target: "http://127.0.0.1:8787",
        changeOrigin: true,
      },
      "/packages": {
        target: "http://127.0.0.1:8787",
        changeOrigin: true,
      },
    },
  },
});

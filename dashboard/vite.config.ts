import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// In development, API calls go to a local platform (HOMEFLARE_API, default :8787).
const api = process.env.HOMEFLARE_API ?? "http://127.0.0.1:8787";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: {
      "/client": { target: api, changeOrigin: false },
      "/homeflare": { target: api, changeOrigin: false },
    },
  },
  build: { outDir: "dist", emptyOutDir: true },
});

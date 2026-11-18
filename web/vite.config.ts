import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The dashboard lives under /dashboard/ so every other path on the domain can be a short code.
export default defineConfig({
  base: "/dashboard/",
  plugins: [react()],
  server: { port: 5176, proxy: { "/api": "http://localhost:8000" } },
});

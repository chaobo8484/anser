import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import wails from "@wailsio/runtime/plugins/vite";
import path from "node:path";

// https://vitejs.dev/config/
export default defineConfig({
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  // Tailwind plugin only serves shadcn / assistant-ui generated components:
  // the project's original UI still uses its own styles from styles/*.css; the two coexist.
  plugins: [react(), tailwindcss(), wails("./bindings")],
  resolve: {
    // Matches tsconfig paths, otherwise "@/" won't resolve at runtime.
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
});

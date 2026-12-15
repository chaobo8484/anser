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
  // Tailwind 插件只服务 shadcn / assistant-ui 生成的组件：
  // 项目原有的界面仍用 styles/*.css 那套自带样式，两者并存。
  plugins: [react(), tailwindcss(), wails("./bindings")],
  resolve: {
    // 和 tsconfig 的 paths 保持一致，否则运行时会解析不到 "@/"。
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
});

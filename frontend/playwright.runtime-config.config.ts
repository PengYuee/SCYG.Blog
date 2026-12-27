import { defineConfig } from "@playwright/test"
import { blogOrigin, httpsServer } from "./tests/e2e/https"

/** 运行时配置契约只使用已构建产物与本机 Microsoft Edge。 */
export default defineConfig({
  testDir: "./tests/e2e/runtime-config",
  testMatch: "**/*.spec.ts",
  reporter: "list",
  use: {
    baseURL: blogOrigin,
    channel: "msedge",
    viewport: { width: 1440, height: 900 },
  },
  webServer: httpsServer("preview"),
})

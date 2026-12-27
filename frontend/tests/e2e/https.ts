export const blogOrigin = "https://blog.localhost:4173"

export function httpsServer(mode: "e2e" | "preview") {
  return {
    command: `node tests/e2e/https-server.mjs ${mode}`,
    port: 4173,
    reuseExistingServer: false,
    timeout: mode === "e2e" ? 120_000 : 60_000,
  }
}

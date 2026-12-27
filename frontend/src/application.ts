import { createPinia } from "pinia"
import { createApp } from "vue"
import App from "@/App.vue"
import type { RuntimeConfig } from "@/config/runtime"
import { runtimeConfigKey } from "@/config/runtime-provider"
import { apiServicesKey, createApiServices } from "@/request/api-services"
import { configureAuthorAuth } from "@/request/auth-policy"
import { http } from "@/request/http"
import { router } from "@/router"
import { authSessionKey, createAuthSessionController } from "@/services/auth-session"
import { scrollRestoration, scrollRestorationKey } from "@/services/scroll-restoration"
import { useAuthStore } from "@/stores/auth"

/** 创建、配置并挂载 Vue 应用。 */
export function mountApplication(config: RuntimeConfig): void {
  const app = createApp(App)
  const pinia = createPinia()
  app.use(pinia)

  const apiServices = createApiServices(http, config.serverUrl)
  try { window.localStorage.removeItem("scyg.auth.session") } catch { /* 不读取旧令牌，禁用存储不影响公开页面。 */ }
  const channel = typeof BroadcastChannel === "undefined" ? undefined : new BroadcastChannel("scyg.auth")
  const notify = () => channel?.postMessage("refresh")
  const authSession = createAuthSessionController(apiServices.auth, useAuthStore(pinia), notify)
  configureAuthorAuth(authSession.captureAuthor)
  const refresh = () => { void authSession.restore("passive") }
  if (channel) channel.onmessage = refresh
  // 换号回调可能已写 Cookie，但落地页没有广播。即使旧 me 在途也要换代，
  // 否则它返回的旧用户会重新显示草稿。并排窗口切焦时没有可见性变化。
  window.addEventListener("focus", refresh)
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") refresh()
  })
  window.addEventListener("pageshow", event => {
    if (event.persisted) refresh()
  })
  void authSession.restore()

  scrollRestoration.install()
  app.provide(scrollRestorationKey, scrollRestoration)
  app.provide(runtimeConfigKey, config)
  app.provide(apiServicesKey, apiServices)
  app.provide(authSessionKey, authSession)
  app.use(router)
  app.mount("#app")
}

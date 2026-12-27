import { createPinia } from "pinia"
import { createApp } from "vue"
import App from "@/App.vue"
import "@/assets/main.css"
import { loadRuntimeConfig } from "@/config/runtime"
import { runtimeConfigKey } from "@/config/runtime-provider"
import { apiServicesKey, createApiServices } from "@/request/api-services"
import { configureAuthorAuth } from "@/request/auth-policy"
import { configureHttp, http } from "@/request/http"
import { router } from "@/router"
import { authSessionKey, createAuthSessionController } from "@/services/auth-session"
import { scrollRestoration, scrollRestorationKey } from "@/services/scroll-restoration"
import { useAuthStore } from "@/stores/auth"
import { initializeTheme } from "@/theme/theme"

// 开发宿主先恢复会话再安装正式路由；并发恢复与登录落地由 T13 从实际入口验证。
initializeTheme()
const config = await loadRuntimeConfig()
configureHttp(config)
const app = createApp(App)
const pinia = createPinia()
app.use(pinia)
const services = createApiServices(http, config.serverUrl)
const session = createAuthSessionController(services.auth, useAuthStore(pinia), () => {})
configureAuthorAuth(session.captureAuthor)
app.provide(apiServicesKey, services)
app.provide(authSessionKey, session)
app.provide(runtimeConfigKey, config)
app.provide(scrollRestorationKey, scrollRestoration)
await session.restore()
app.use(router)
app.mount("#app")

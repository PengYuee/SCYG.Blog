import { computed, inject, type ComputedRef, type InjectionKey } from "vue"
import { iamUrl, type AuthApi } from "@/request/api/auth"
import { SessionSuspendedError } from "@/request/auth-policy"
import { HttpRequestError } from "@/request/http-error"
import { clearAuthorAiState, setAuthorAiUser } from "@/services/ai-session-state"
import { authorAccess } from "@/services/author-access"
import type { AuthState, useAuthStore } from "@/stores/auth"

const EXPIRED_REASON = "登录会话已过期，请重新登录"

export type AuthSessionController = ReturnType<typeof createAuthSessionController>
export const authSessionKey: InjectionKey<AuthSessionController> = Symbol("auth-session")
/** 仅在作者布局内提供，公共搜索与公共弹窗不依赖正式会话。 */
export const authorSuspendedKey: InjectionKey<ComputedRef<boolean>> = Symbol("author-suspended")

export function useAuthSession(): AuthSessionController {
  const session = inject(authSessionKey)
  if (session === undefined) throw new Error("缺少认证会话提供者")
  return session
}

/** Cookie 由浏览器维护；每次重新确认身份后，旧请求不再能改变新会话。 */
export function createAuthSessionController(api: AuthApi, store: ReturnType<typeof useAuthStore>, notify: () => void) {
  let generation = 0
  let loggingOut = false
  const suspended = computed(() => store.state.kind === "restoring" || store.state.kind === "unavailable")

  function expire(): void {
    generation++
    clearAuthorAiState()
    store.markExpired(EXPIRED_REASON)
    notify()
  }

  function captureAuthor() {
    if (suspended.value) throw new SessionSuspendedError()
    if (loggingOut || store.state.kind !== "authenticated") {
      throw new HttpRequestError("未确认登录身份", 401, "SESSION_REQUIRED", undefined)
    }
    const own = generation
    const expectedUserId = store.state.session.user.id
    function onUnauthorized(status: 401 | 403 = 401) {
      if (generation !== own || loggingOut) return
      if (status === 401) expire()
      // 403 也可能只是资源或同源校验拒绝。只回查权限，不退出、不重放。
      else void restore("passive")
    }
    return { expectedUserId, onUnauthorized }
  }

  async function restore(source: "active" | "passive" = "active"): Promise<void> {
    // 退出成功后整页跳转，失败后统一回查；期间的跨标签页通知不能抢占退出结果。
    if (loggingOut) return
    const own = ++generation
    // 复核期间和暂时失败时均不提供旧身份；只有布局可以保留已挂载的隐藏页面。
    store.markRestoring()
    // 落地和手动重试时 Cookie 可能已换号，不等本页 me 成功才通知其他页。
    if (source === "active") notify()
    try {
      const session = await api.me()
      if (own !== generation) return
      if (authorAccess(session).ai) setAuthorAiUser(session.user.id)
      else clearAuthorAiState()
      store.markAuthenticated(session)
    } catch (error) {
      if (own !== generation) return
      const status = error instanceof HttpRequestError ? error.status : undefined
      if (status === 401 || status === 403) {
        clearAuthorAiState()
        if (status === 401) store.markAnonymous()
        else store.markDenied()
      } else {
        store.markUnavailable()
      }
    }
  }

  async function logout(): Promise<void> {
    if (loggingOut || store.state.kind !== "authenticated") return
    loggingOut = true
    generation++
    let logoutUrl: string
    try {
      logoutUrl = (await api.logout()).logoutUrl
    } catch (error) {
      // 即使 IAM 暂不可用，服务端也可能已清除本站 Cookie。只回查，不重发退出。
      loggingOut = false
      await restore()
      throw error
    }
    clearAuthorAiState()
    store.markAnonymous()
    notify()
    loggingOut = false
    const target = iamUrl(logoutUrl)
    if (!target) throw new Error("IAM 退出地址无效")
    window.location.replace(target)
  }

  return { restore, logout, currentState: (): AuthState => store.state, captureAuthor, suspended }
}

import type { NavigationGuard, RouteLocationNormalized } from "vue-router"
import { currentAccess } from "@/services/author-access"
import { useAuthSession } from "@/services/auth-session"
import type { AuthState } from "@/stores/auth"

/** 未确认身份时只显示作者布局中的恢复或登录提示，不挂载业务页面。 */
export function authorRedirect(to: RouteLocationNormalized, state: AuthState) {
  if (!to.meta.authorOnly || state.kind !== "authenticated") return undefined
  const access = currentAccess(state)
  if (to.name === "author") return { name: access.entry ?? "home", replace: true }
  return to.meta.access && access[to.meta.access] ? undefined : { name: "home", replace: true }
}

export const authNavigationGuard: NavigationGuard = (to) => {
  if (!to.meta.authorOnly) return true
  return authorRedirect(to, useAuthSession().currentState()) ?? true
}

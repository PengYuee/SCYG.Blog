import { inject, onBeforeUnmount, watch, type InjectionKey } from "vue"
import { useRouter } from "vue-router"
import { useUiStore } from "@/stores/ui"

export type AuthorExit = { locked: boolean; reason?: string; release?: () => void }
export const logoutLock: InjectionKey<AuthorExit> = Symbol("author-logout-lock")

/** 只限制本页主动退出，不注册路由或浏览器离开守卫。 */
export function useLogoutLock(writing: () => boolean, reason: string, release?: () => void) {
  const exit = inject(logoutLock, null)
  if (!exit) return
  exit.reason = reason
  if (release) exit.release = release
  watch(writing, busy => { exit.locked = busy }, { flush: "sync", immediate: true })
  onBeforeUnmount(() => {
    exit.locked = false
    delete exit.reason
    delete exit.release
  })
}

export function useWriteNavigation(writing: () => boolean, release?: () => void) {
  useLogoutLock(writing, "请等待保存或图片上传结束", release)
  const router = useRouter()
  const ui = useUiStore()
  const starts = new WeakMap<object, number>()
  let revision = 0
  function block() {
    if (writing()) ui.showToast("warning", "正在保存", "请等待保存结束后再离开页面")
    else ui.showToast("info", "已保留当前页面", "导航期间发生了写入，请重新选择要前往的页面")
    return false
  }
  function confirmUnload(event: BeforeUnloadEvent) {
    event.preventDefault()
    event.returnValue = true
  }
  watch(writing, busy => {
    if (busy) revision++
    if (busy) window.addEventListener("beforeunload", confirmUnload)
    else window.removeEventListener("beforeunload", confirmUnload)
  }, { flush: "sync", immediate: true })
  const removeStart = router.beforeEach(to => {
    if (writing()) return block()
    starts.set(to, revision)
    return true
  })
  const removeResolve = router.beforeResolve(to => {
    if (writing() || (starts.has(to) && starts.get(to) !== revision)) return block()
    return true
  })
  onBeforeUnmount(() => {
    removeStart()
    removeResolve()
    window.removeEventListener("beforeunload", confirmUnload)
  })
}

import type { AuthState } from "@/stores/auth"
import { currentAccess } from "@/services/author-access"
import { HttpRequestError } from "@/request/http-error"
import { ApiParseError } from "@/types/api"

export function outcomeUnknown(error: unknown): boolean {
  return error instanceof ApiParseError || (error instanceof HttpRequestError &&
    (error.status === undefined || error.status >= 500 || error.status === 408))
}

/** 受保护的写操作领域。 */
export type MutationDomain = "create" | "createPublished" | "edit" | "publish" | "archive" | "delete" | "taxonomy" | "image"

/** 分类与标签写入共享的稳定 mutation 领域。 */
export const TAXONOMY_MUTATION_DOMAIN = "taxonomy" as const

/** 写操作被策略阻断的稳定结构化错误。 */
export type MutationBlockedError = {
  /** 稳定错误代码。 */ readonly code: "MUTATION_BLOCKED"
  /** 被阻断的适配器领域。 */ readonly domain: MutationDomain
  /** 面向调用方的可操作原因。 */ readonly reason: string
}

/** 守卫执行结果；预期阻断不使用异常。 */
export type MutationResult<Value> =
  | { readonly ok: true; readonly value: Value }
  | { readonly ok: false; readonly error: MutationBlockedError }

/** 单一写操作守卫契约。 */
export type MutationGuard = {
  /** 惰性执行适配器，保证拒绝发生在调用之前。 */
  readonly execute: <Value>(domain: MutationDomain, operation: () => Promise<Value>) => Promise<MutationResult<Value>>
}

/** 创建供 article、taxonomy 与 image 适配器共享的认证写入守卫。 */
export function createMutationGuard(currentState: () => AuthState, onContentWritten?: () => void): MutationGuard {
  const initial = currentState()
  const author = initial.kind === "authenticated" ? initial.session.user.id : undefined
  return {
    async execute<Value>(domain: MutationDomain, operation: () => Promise<Value>): Promise<MutationResult<Value>> {
      const state = currentState()
      if (state.kind !== "authenticated" || state.session.user.id !== author) {
        return { ok: false, error: { code: "MUTATION_BLOCKED", domain, reason: "请先登录后再执行写作操作" } }
      }
      const access = currentAccess(state)
      const allowed = domain === "image" ? access.upload
        : domain === "createPublished" ? access.create && access.publish : access[domain]
      if (!allowed) return { ok: false, error: { code: "MUTATION_BLOCKED", domain, reason: "当前账号没有该操作权限" } }
      try {
        const value = await operation()
        if (domain !== "image") onContentWritten?.()
        return { ok: true, value }
      } catch (error) {
        if (domain !== "image" && (outcomeUnknown(error) ||
          (error instanceof HttpRequestError && (error.status === 404 || error.status === 412)))) {
          onContentWritten?.()
        }
        throw error
      }
    },
  }
}

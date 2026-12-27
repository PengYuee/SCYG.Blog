import { Permission } from "@/generated/permissions"
import type { AuthState } from "@/stores/auth"

type Session = Extract<AuthState, { kind: "authenticated" }>["session"]

/** 会话只提供权限事实。编辑入口还要能读取原文，状态操作不借用编辑权。 */
export function authorAccess(session?: Session) {
  const has = (permission: typeof Permission[keyof typeof Permission]) =>
    !!session && (session.allPermissions || session.permissions.includes(permission))
  const read = has(Permission.ArticleRead)
  const edit = has(Permission.ArticleEdit)
  const create = has(Permission.ArticleCreate)
  const taxonomy = has(Permission.TaxonomyManage)
  return {
    read, create, taxonomy,
    edit: read && edit,
    upload: create || edit,
    publish: has(Permission.ArticlePublish),
    archive: has(Permission.ArticleArchive),
    delete: has(Permission.ArticleDelete),
    ai: read && has(Permission.AiUse),
    entry: read ? "author-articles" : create ? "author-article-new" : taxonomy ? "author-taxonomy" : undefined,
  }
}

export type AuthorAccess = ReturnType<typeof authorAccess>

export function currentAccess(state: AuthState): AuthorAccess {
  return authorAccess(state.kind === "authenticated" ? state.session : undefined)
}

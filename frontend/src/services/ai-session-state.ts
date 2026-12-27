const AUTHOR_PREFIX = "scyg.ai.author."
const listeners = new Set<() => void>()
const USER_KEY = `${AUTHOR_PREFIX}subject`
let authorId: string | undefined
export function onAuthorSessionChange(listener: () => void): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}
export function clearAuthorAiState(): void {
  authorId = undefined
  for (const listener of listeners) listener()
  try {
    for (let index = sessionStorage.length - 1; index >= 0; index -= 1) {
      const key = sessionStorage.key(index)
      if (key?.startsWith(AUTHOR_PREFIX)) sessionStorage.removeItem(key)
    }
  } catch { /* Clearing browser storage is best effort; listeners already invalidated memory. */ }
}
/** 仅用 me 返回的本地用户 ID 隔离任务；旧版含令牌的标识不再复用。 */
export function setAuthorAiUser(userId: string): void {
  if (authorId === userId) return
  let previous = authorId
  if (previous === undefined) {
    try { previous = sessionStorage.getItem(USER_KEY) ?? undefined } catch { /* 仅使用内存。 */ }
  }
  if (previous !== userId) clearAuthorAiState()
  authorId = userId
  try { sessionStorage.setItem(USER_KEY, userId) } catch { /* 仅使用内存。 */ }
}
export function authorTabSubject(): string {
  if (!authorId) throw new Error("未确认作者身份")
  return authorId
}
export function readTabState<T>(key: string, fallback: T): T {
  try { const value = sessionStorage.getItem(key); return value === null ? fallback : JSON.parse(value) as T } catch { return fallback }
}
export function saveTabState(key: string, value: unknown): void {
  try { sessionStorage.setItem(key, JSON.stringify(value)) } catch { /* Storage restrictions do not stop the in-memory operation. */ }
}

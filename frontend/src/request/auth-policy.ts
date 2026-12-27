import { HttpRequestError } from "@/request/http-error"

export type RequestAuth = "author" | "session" | "anonymous" | "none"
/** 请求尚未发送，并非服务端拒绝了本次会话。 */
export class SessionSuspendedError extends Error {
  constructor() { super("会话尚未确认") }
}
export type AccessFailure = (status: 401 | 403) => void
export const EXPECTED_USER_HEADER = "X-Expected-User-Id"
type AuthorRequest = {
  readonly expectedUserId: string
  readonly onUnauthorized: AccessFailure
}
type RequestIdentity = {
  readonly credentials: "same-origin" | "omit"
  readonly expectedUserId?: string
  readonly bearer?: string
  readonly onUnauthorized?: AccessFailure
}

let authorRequest: () => AuthorRequest
let anonymousToken: () => string | undefined = () => undefined
let invalidateAnonymous: () => void

export function configureAuthorAuth(captureAuthor: () => AuthorRequest): void {
  authorRequest = captureAuthor
}

export function configureAnonymousAuth(token: () => string | undefined, invalidate: () => void): void {
  anonymousToken = token
  invalidateAnonymous = invalidate
}

/** HTTP 与事件流在发起时固定身份；会话接口由控制器自行处理 401。 */
export function requestIdentity(domain: RequestAuth): RequestIdentity {
  if (domain === "none") return { credentials: "omit" }
  if (domain === "session") return { credentials: "same-origin" }
  if (domain === "author") return { credentials: "same-origin", ...authorRequest() }

  const bearer = anonymousToken()
  if (!bearer) throw new HttpRequestError("匿名凭证已丢失或过期", 401, "ANONYMOUS_SESSION_EXPIRED", undefined)
  return {
    credentials: "omit",
    bearer,
    onUnauthorized(status) {
      if (status === 401 && anonymousToken() === bearer) invalidateAnonymous()
    },
  }
}

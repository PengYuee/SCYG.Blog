import { createPinia } from "pinia"
import { vi } from "vitest"
import type { AuthApi } from "@/request/api/auth"
import type { AuthSession } from "@/request/generated"
import { createAuthSessionController } from "@/services/auth-session"
import { useAuthStore } from "@/stores/auth"
import { createFakeSession } from "../fixtures/fake-author"

export function blogSession(id?: string, permissions = ["article.read"]): AuthSession {
  return createFakeSession(id, permissions)
}

type AuthFixture = {
  readonly controller: ReturnType<typeof createAuthSessionController>
  readonly store: ReturnType<typeof useAuthStore>
  readonly me: ReturnType<typeof vi.fn<AuthApi["me"]>>
  readonly logout: ReturnType<typeof vi.fn<AuthApi["logout"]>>
  readonly notify: ReturnType<typeof vi.fn<() => void>>
}

export function authFixture(): AuthFixture {
  const me = vi.fn<AuthApi["me"]>().mockResolvedValue(blogSession())
  const logout = vi.fn<AuthApi["logout"]>()
  const notify = vi.fn<() => void>()
  const store = useAuthStore(createPinia())
  const controller = createAuthSessionController({ me, logout }, store, notify)
  return { controller, store, me, logout, notify }
}

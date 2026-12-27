import { describe, expect, it, vi } from "vitest"
import { createMutationGuard, type MutationDomain } from "@/services/mutation-guard"
import type { AuthState } from "@/stores/auth"
import { blogSession } from "./auth-fixture"

const anonymous: AuthState = { kind: "anonymous" }

describe("authenticated mutation guard", () => {
  it.each(["create", "edit", "taxonomy", "image"] as const)("blocks anonymous %s mutations before adapter invocation", async (domain) => {
    const adapter = vi.fn(async () => `${domain}-called`)
    const result = await createMutationGuard(() => anonymous).execute(domain, adapter)

    expect(result).toEqual({ ok: false, error: { code: "MUTATION_BLOCKED", domain, reason: "请先登录后再执行写作操作" } })
    expect(adapter).not.toHaveBeenCalled()
  })

  it.each<[string[], MutationDomain, MutationDomain]>([
    [["article.create"], "create", "createPublished"],
    [["article.create"], "image", "taxonomy"],
    [["article.create", "article.publish"], "createPublished", "edit"],
    [["article.read", "article.edit"], "edit", "publish"],
    [["article.edit"], "image", "edit"],
    [["article.publish"], "publish", "createPublished"],
    [["article.archive"], "archive", "delete"],
    [["article.delete"], "delete", "archive"],
    [["taxonomy.manage"], "taxonomy", "image"],
  ])("%j 允许 %s，不附赠 %s", async (permissions, allowed, denied) => {
    const session = blogSession(undefined, permissions)
    const guard = createMutationGuard(() => ({ kind: "authenticated", session }))
    const adapter = vi.fn(async () => "created")
    const result = await guard.execute(allowed, adapter)

    expect(result).toEqual({ ok: true, value: "created" })
    expect(adapter).toHaveBeenCalledOnce()
    expect(await guard.execute(denied, adapter)).toMatchObject({
      ok: false, error: { code: "MUTATION_BLOCKED", domain: denied, reason: "当前账号没有该操作权限" },
    })
    expect(adapter).toHaveBeenCalledOnce()
  })

  it("同一页面撤销编辑权或换为全权限账号后，旧操作都不能提交", async () => {
    let session = blogSession(undefined, ["article.read", "article.edit"])
    const guard = createMutationGuard(() => ({ kind: "authenticated", session }))
    const adapter = vi.fn(async () => "edited")
    session = blogSession()
    expect(await guard.execute("edit", adapter)).toMatchObject({ ok: false })
    session = { ...blogSession("b".repeat(32)), allPermissions: true }
    expect(await guard.execute("edit", adapter)).toMatchObject({ ok: false })
    expect(adapter).not.toHaveBeenCalled()
    const fresh = createMutationGuard(() => ({ kind: "authenticated", session }))
    expect(await fresh.execute("edit", adapter)).toEqual({ ok: true, value: "edited" })
  })
})

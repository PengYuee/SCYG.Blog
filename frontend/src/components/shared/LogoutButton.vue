<script setup lang="ts">
import { ref } from "vue"
import type { AuthorExit } from "@/composables/use-write-navigation"
import { useAuthSession } from "@/services/auth-session"
import { useUiStore } from "@/stores/ui"

const props = defineProps<{ exit?: AuthorExit }>()
const emit = defineEmits<{ pending: [value: boolean] }>()
const auth = useAuthSession()
const ui = useUiStore()
const pending = ref(false)

async function logout(): Promise<void> {
  if (pending.value || auth.currentState().kind !== "authenticated") return
  if (props.exit?.locked) {
    ui.showToast("warning", "暂时无法退出", props.exit.reason)
    return
  }
  pending.value = true
  emit("pending", true)
  try {
    // 先用旧身份发起图片取消，不等待清理结果，也不重放退出请求。
    props.exit?.release?.()
    await auth.logout()
  } catch {
    const signedOut = auth.currentState().kind === "anonymous"
    ui.showToast("error", "未能完成统一退出", signedOut ? "本站已退出，IAM 登录可能仍然有效" : "请刷新页面确认登录状态")
  } finally {
    pending.value = false
    emit("pending", false)
  }
}
</script>

<template>
  <button type="button" :disabled="pending" @click="logout">{{ pending ? "正在退出…" : "退出登录" }}</button>
</template>

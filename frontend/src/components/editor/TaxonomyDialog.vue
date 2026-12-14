<script setup lang="ts">
import { computed } from "vue"
import AppModal from "@/components/shared/AppModal.vue"
import type { useAuthorTaxonomy } from "@/composables/use-author-taxonomy"

const props = defineProps<{ taxonomy: ReturnType<typeof useAuthorTaxonomy>; editor?: boolean }>()
const { dialog, pending, writing, articleBusy, name, submit, close, invalid, tooLong, control, failedRead, retryRead } = props.taxonomy
const label = computed(() => dialog.value?.kind === "tag" ? "标签" : "分类")
const field = computed(() => dialog.value?.kind === "tag" ? "tag" : "article-type")
const title = computed(() => {
  switch (dialog.value?.type) {
    case "create": return `${props.editor ? "新增" : "新建"}${label.value}`
    case "update": return `修改${label.value}`
    case "delete": return props.editor ? "确认删除分类" : "确认删除"
    default: return ""
  }
})
function enter(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  event.preventDefault()
  if (!event.repeat) void submit()
}
const operation = computed(() => {
  if (!props.editor && dialog.value?.type === "update") {
    return field.value === "tag" ? "taxonomy-update-tag" : "taxonomy-update"
  }
  return `${dialog.value?.type}-${field.value}`
})
</script>

<template>
  <p v-if="pending && !writing" role="status" class="text-sm text-text-secondary">正在读取最新分类与标签…</p>
  <div v-if="failedRead" role="alert" data-testid="taxonomy-read-error" class="break-words rounded-lg border border-error bg-error-soft p-4">
    {{ failedRead.item.kind === "tag" ? "标签" : "分类" }}“{{ failedRead.submittedName }}”
    <span v-if="failedRead.item.type !== 'create'">（#{{ failedRead.item.target.id }}）</span>
    <span v-if="failedRead.item.type === 'create'">创建结果未确认，请重新读取后核对。</span>
    <span v-else>最新状态未加载，请重新读取后再操作。</span>
    <span v-if="editor && failedRead.item.type !== 'create'">
      {{ failedRead.item.kind === "tag" ? "若已选中，可取消选择后保存。" : "若已选中，可改选其他分类后保存。" }}
    </span>
    <span v-if="failedRead.unauthenticated">登录已失效，请在另一个标签页登录后返回此页。</span>
    <button type="button" class="min-h-11 px-4 text-accent" :disabled="pending || articleBusy" @click="retryRead">重新读取</button>
  </div>
  <AppModal
    :open="!!dialog"
    :title="title"
    :description="dialog?.type === 'delete' ? `将删除“${dialog.target.name}”，此操作不可撤销。` : ''"
    @close="close"
  >
    <label v-if="dialog && dialog.type !== 'delete'" class="grid gap-2 text-sm font-medium">
      {{ label }}名称
      <input
        v-model="name"
        :data-testid="`${dialog.type === 'create' ? '' : editor ? 'update-' : 'taxonomy-update-'}${field}-name`"
        class="h-11 rounded-[var(--radius-control)] border border-border bg-surface px-3"
        :disabled="pending"
        @keydown.enter="enter"
      />
      <span v-if="tooLong" role="alert" class="text-error">{{ label }}名称不能超过 60 个字符</span>
      <span v-else-if="control" role="alert" class="text-error">{{ label }}名称不能包含控制字符</span>
    </label>
    <template #footer>
      <button type="button" :data-testid="`cancel-${operation}`" class="min-h-11 px-4 disabled:opacity-60" :disabled="pending" @click="close">取消</button>
      <button
        v-if="dialog?.type === 'delete'"
        type="button"
        :data-testid="`confirm-${operation}`"
        class="min-h-11 rounded-[var(--radius-control)] bg-error px-4 font-semibold text-canvas disabled:opacity-60"
        :disabled="pending"
        :aria-busy="pending"
        @click="submit"
      >{{ pending ? "删除中…" : "确认删除" }}</button>
      <button
        v-else
        type="button"
        :data-testid="`submit-${operation}`"
        class="min-h-11 rounded-[var(--radius-control)] bg-accent px-4 font-semibold text-canvas disabled:opacity-60"
        :disabled="pending || articleBusy || invalid"
        :aria-busy="pending"
        @click="submit"
      >{{ dialog?.type === "create" ? (pending ? "创建中…" : "创建") : (pending ? "保存中…" : "保存") }}</button>
    </template>
  </AppModal>
</template>

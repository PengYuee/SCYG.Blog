<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue"
import TaxonomyDialog from "@/components/editor/TaxonomyDialog.vue"
import AppToast from "@/components/shared/AppToast.vue"
import { useAuthorTaxonomy } from "@/composables/use-author-taxonomy"
import { useWriteNavigation } from "@/composables/use-write-navigation"
import { useAuthorRuntime, type AuthorRuntime } from "@/services/author-runtime"
import { useUiStore } from "@/stores/ui"

const props = defineProps<{ readonly runtime?: AuthorRuntime }>()
const runtime = props.runtime ?? useAuthorRuntime()
const taxonomy = useAuthorTaxonomy(runtime)
const { articleTypes, tags, open, writing, locked } = taxonomy
useWriteNavigation(() => writing.value)
const groups = computed(() => [
  { kind: "articleType", label: "分类", items: articleTypes.value },
  { kind: "tag", label: "标签", items: tags.value },
] as const)
const ui = useUiStore()
const initialization = ref<"loading" | "ready" | "error">("loading")
let active = true
onBeforeUnmount(() => { active = false })

async function refresh() {
  initialization.value = "loading"
  try {
    await taxonomy.load()
    initialization.value = "ready"
  } catch {
    if (!active) return
    initialization.value = "error"
    ui.showToast("error", "分类加载失败", "请重试载入分类与标签")
  }
}
onMounted(refresh)
</script>

<template>
  <div class="grid gap-6">
    <AppToast />
    <header>
      <p class="text-sm text-text-secondary">受保护的作者工作区</p>
      <h1 class="font-display text-3xl font-bold">分类与标签</h1>
    </header>
    <TaxonomyDialog :taxonomy="taxonomy" />
    <p v-if="initialization === 'loading'" role="status" class="rounded-[var(--radius-card)] border border-border bg-surface p-6">正在载入分类与标签…</p>
    <section v-else-if="initialization === 'error'" role="alert" class="rounded-[var(--radius-card)] border border-error bg-error-soft p-6">
      <h2 class="font-semibold text-error">分类加载失败</h2>
      <button data-testid="retry-taxonomy-init" class="mt-4 rounded-lg bg-accent px-4 py-3 font-semibold text-canvas" @click="refresh">重新载入</button>
    </section>
    <section v-else class="grid grid-cols-2 gap-6">
      <div v-for="group in groups" :key="group.kind" class="rounded-[var(--radius-card)] border border-border bg-surface p-6">
        <div class="mb-4 flex items-center justify-between">
          <h2 class="text-lg font-semibold">文章{{ group.label }}</h2>
          <button
            :data-testid="group.kind === 'tag' ? 'create-tag' : 'create-article-type'"
            class="rounded-lg bg-accent px-4 py-3 text-sm font-semibold text-canvas disabled:opacity-60"
            :disabled="locked"
            @click="open({ type: 'create', kind: group.kind })"
          >新建{{ group.label }}</button>
        </div>
        <ul class="divide-y divide-border-subtle">
          <li v-for="item in group.items" :key="item.id" class="flex min-h-14 items-center justify-between">
            <span>{{ item.name }}</span>
            <span class="flex items-center">
              <button
                type="button" class="min-h-11 px-3 text-accent disabled:opacity-60"
                :disabled="locked" :aria-label="`修改${group.label}“${item.name}”`"
                @click="open({ type: 'update', kind: group.kind, target: item })"
              >修改</button>
              <button
                type="button" class="min-h-11 px-3 text-error disabled:opacity-60"
                :disabled="locked" :aria-label="`删除${group.label}“${item.name}”`"
                @click="open({ type: 'delete', kind: group.kind, target: item })"
              >删除</button>
            </span>
          </li>
        </ul>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, shallowRef } from "vue"
import { RouterLink } from "vue-router"
import ArticleByline from "@/components/article/ArticleByline.vue"
import { HttpRequestError } from "@/request/http-error"
import { useAuthorRuntime } from "@/services/author-runtime"
import type { PageResult } from "@/types/api"
import { articleStatusLabels, type ArticleDetail } from "@/types/article"

const runtime = useAuthorRuntime()
const query = ref("")
const page = shallowRef<PageResult<ArticleDetail>>()
const error = ref("")
const loading = ref(false)
let keyword = ""
let requestedPage = 0
let active = true

async function load(index: number, q = keyword) {
  if (loading.value) return
  loading.value = true
  keyword = q
  requestedPage = index
  page.value = undefined
  error.value = ""
  try {
    const result = await runtime.articles.list({ q, pageModel: { pageIndex: index, pageSize: 20 } })
    if (active) page.value = result
  } catch (cause) {
    if (!active) return
    error.value = cause instanceof HttpRequestError && cause.status === 403
      ? "没有查看管理文章的权限。" : "文章列表暂时无法加载。"
  } finally {
    loading.value = false
  }
}
onMounted(() => load(0))
onBeforeUnmount(() => { active = false })
</script>

<template>
  <section class="mx-auto grid max-w-5xl gap-6" aria-labelledby="articles-title">
    <header class="flex items-end justify-between gap-6">
      <h1 id="articles-title" class="font-display text-3xl font-bold">文章管理</h1>
      <form role="search" class="flex gap-3" @submit.prevent="load(0, query.trim())">
        <input v-model="query" type="search" aria-label="搜索标题或摘要" placeholder="搜索标题或摘要" maxlength="200"
          class="min-h-11 w-72 rounded-lg border border-border bg-surface px-4" />
        <button class="rounded-lg bg-accent-soft px-5 font-semibold text-accent hover:bg-surface-hover disabled:opacity-60" :disabled="loading">搜索</button>
      </form>
    </header>
    <div class="rounded-[var(--radius-card)] border border-border-subtle bg-surface px-6 shadow-[var(--shadow-card)]" :aria-busy="loading">
      <p v-if="loading" role="status" class="py-8">正在加载文章…</p>
      <div v-else-if="error" role="alert" class="flex items-center gap-4 py-6">
        <p>{{ error }}</p>
        <button type="button" class="min-h-11 px-3 text-accent hover:underline" @click="load(requestedPage)">重新加载</button>
      </div>
      <template v-else-if="page">
        <p v-if="!page.items.length" class="py-8 text-text-secondary">{{ keyword ? "没有找到匹配的文章。" : "暂无文章。" }}</p>
        <ul class="divide-y divide-border-subtle">
          <li v-for="article in page.items" :key="article.id" class="flex items-center gap-6 py-4">
            <span class="w-20 shrink-0 rounded-lg px-3 py-2 text-center text-sm font-semibold"
              :class="article.status === 1 ? 'bg-warning-soft text-warning' : article.status === 2 ? 'bg-success-soft text-success' : 'bg-surface-muted text-text-secondary'">
              {{ articleStatusLabels[article.status] }}
            </span>
            <div class="min-w-0 flex-1">
              <h2 class="break-words text-lg font-semibold">
                <RouterLink :to="`/author/articles/${article.id}`" class="inline-flex min-h-11 items-center hover:text-accent">{{ article.title }}</RouterLink>
              </h2>
              <div class="flex flex-wrap items-center gap-4 text-sm text-text-secondary">
                <ArticleByline :author="article.author" />
                <span class="max-w-48 truncate">{{ article.articleType.name }}</span>
                <time :datetime="article.createdAt">{{ article.createdAt.slice(0, 10) }}</time>
              </div>
            </div>
            <RouterLink v-if="runtime.access.edit && article.status !== 3" :to="`/author/articles/${article.id}/edit`" class="rounded-lg px-4 py-3 text-accent hover:bg-accent-soft">编辑</RouterLink>
          </li>
        </ul>
        <nav aria-label="管理文章分页" class="flex items-center justify-end gap-3 border-t border-border-subtle py-4 text-sm">
          <span class="mr-auto text-text-secondary">共 {{ page.totalItems }} 篇</span>
          <button class="min-h-11 rounded-lg px-3 enabled:hover:bg-surface-hover disabled:opacity-50" :disabled="!page.pageIndex" @click="load(page.pageIndex - 1)">上一页</button>
          <span>第 {{ page.pageIndex + 1 }} 页</span>
          <button class="min-h-11 rounded-lg px-3 enabled:hover:bg-surface-hover disabled:opacity-50" :disabled="page.pageIndex + 1 >= page.totalPages" @click="load(page.pageIndex + 1)">下一页</button>
        </nav>
      </template>
    </div>
  </section>
</template>

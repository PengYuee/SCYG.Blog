<script setup lang="ts">
import { ChatBubbleLeftIcon, EyeIcon, HandThumbUpIcon, PhotoIcon } from "@heroicons/vue/20/solid"
import { ref } from "vue"
import { RouterLink } from "vue-router"
import ArticleByline from "@/components/article/ArticleByline.vue"
import type { ArticleSummary, PublicArticleTypeSummary } from "@/types/article"

/** 文章卡片输入属性。 */
type Props = {
  /** 文章摘要。 */ readonly article: ArticleSummary
  /** 已解析的可选分类。 */ readonly category?: PublicArticleTypeSummary | undefined
  /** 阅读列表不保留缺失配图占位。 */ readonly horizontal?: boolean | undefined
}

defineProps<Props>()
/** 分类图片是否加载失败。 */
const imageFailed = ref(false)
</script>

<template>
  <article class="blog-card group flex min-w-0 flex-col overflow-hidden" :class="{ 'article-card--horizontal': horizontal }">
    <div v-if="!horizontal || (category?.imageUrl && !imageFailed)" class="article-cover aspect-[16/10] overflow-hidden bg-surface-muted">
      <img v-if="category?.imageUrl && !imageFailed" :src="category.imageUrl" width="640" height="400" class="size-full object-cover transition duration-[var(--duration-standard)] group-hover:scale-[1.03]" :alt="`${category.name}分类配图`" loading="lazy" @error="imageFailed = true" />
      <div v-else class="flex size-full items-center justify-center text-text-tertiary" role="img" :aria-label="`${category?.name ?? '文章'}暂无分类配图`"><PhotoIcon class="size-10" aria-hidden="true" /></div>
    </div>
    <div class="article-copy flex flex-1 flex-col p-5">
      <p class="article-category text-xs font-semibold uppercase tracking-wider text-accent">{{ category?.name ?? "未分类" }}</p>
      <h3 class="article-title mt-2 text-pretty font-[family-name:var(--font-family-display)] text-xl font-semibold leading-[var(--line-height-h3)] text-text-primary">
        <RouterLink :to="`/articles/${article.id}`" class="rounded-sm group-hover:text-accent group-focus-within:text-accent">{{ article.title }}</RouterLink>
      </h3>
      <p class="mt-3 line-clamp-3 text-pretty text-sm leading-[var(--line-height-small)] text-text-secondary">{{ article.digest }}</p>
      <div class="article-meta mt-auto flex flex-wrap items-center justify-between gap-3 border-t border-border-subtle pt-4 text-xs text-text-secondary">
        <ArticleByline :author="article.author" />
        <time :datetime="article.createdAt">{{ article.createdAt.slice(0, 10) }}</time>
        <span class="flex items-center gap-3">
          <span class="inline-flex items-center gap-1" :aria-label="`${article.visited} 次阅读`"><EyeIcon class="size-4" aria-hidden="true" />{{ article.visited }}</span>
          <span class="inline-flex items-center gap-1" :aria-label="`${article.support} 个赞`"><HandThumbUpIcon class="size-4" aria-hidden="true" />{{ article.support }}</span>
          <span class="inline-flex items-center gap-1" :aria-label="`${article.comment} 条评论`"><ChatBubbleLeftIcon class="size-4" aria-hidden="true" />{{ article.comment }}</span>
        </span>
      </div>
    </div>
  </article>
</template>

<style scoped>
.article-card--horizontal { flex-direction: row-reverse; align-items: flex-start; padding: var(--space-6); gap: var(--space-5); }
.article-card--horizontal .article-copy { min-width: 0; padding: 0; }
.article-card--horizontal .article-cover { flex-shrink: 0; width: calc(var(--space-24) + var(--space-8)); aspect-ratio: 1; border-radius: var(--radius-control); }
.article-card--horizontal .article-category { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-transform: none; letter-spacing: normal; }
.article-card--horizontal .article-title { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; overflow-wrap: anywhere; }
.article-card--horizontal .article-copy > p { overflow-wrap: anywhere; }
.article-card--horizontal .article-meta { flex-wrap: wrap; margin-top: var(--space-5); }
@media (prefers-reduced-motion: reduce) {
  img { transform: none !important; }
}
</style>

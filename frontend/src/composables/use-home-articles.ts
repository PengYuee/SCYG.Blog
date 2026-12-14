import { computed, onMounted, watch } from "vue"
import { useRoute } from "vue-router"
import { useApiServices } from "@/request/api-services"
import { parseHomepageQuery } from "@/router/query"
import { homeFeed, type ArticleFeed } from "@/stores/article-feed"
import { createTaxonomy, type Taxonomy } from "@/stores/taxonomy"
import { useScrollRestoration } from "@/services/scroll-restoration"

export function useHomeArticles(props: { readonly articleFeed?: ArticleFeed | undefined; readonly taxonomy?: Taxonomy | undefined }) {
  const route = useRoute()
  const restoration = useScrollRestoration()
  const services = useApiServices()
  const cache = homeFeed(services.article)
  const feed = props.articleFeed ?? cache.feed
  const taxonomy = props.taxonomy ?? createTaxonomy(services.publicTaxonomy)
  const feedState = computed(() => feed.state)
  const taxonomyState = computed(() => taxonomy.state)
  const parsed = computed(() => parseHomepageQuery(route.query))
  const filters = computed(() => parsed.value.success ? {
    q: parsed.value.data.q,
    ...(parsed.value.data.articleTypeId === undefined ? {} : { articleTypeId: parsed.value.data.articleTypeId }),
    ...(parsed.value.data.tagId === undefined ? {} : { tagId: parsed.value.data.tagId }),
  } : undefined)
  const categories = computed(() => taxonomy.state.kind === "ready" ? taxonomy.state.articleTypes : [])
  const tags = computed(() => taxonomy.state.kind === "ready" ? taxonomy.state.tags : [])
  let initialReady = false
  watch([filters, () => feed.state.kind], ([next, state], previous) => {
    if (next) {
      const applied = feed.state.filters
      const changed = applied.q !== next.q || applied.articleTypeId !== next.articleTypeId || applied.tagId !== next.tagId
      if (changed) feed.resetFilters(next)
      if (changed || state === "idle" || (state === "error" && !previous[0])) {
        void feed.loadNext()
        return
      }
      if (state === "loading") return
    }
    if (!initialReady) {
      initialReady = true
      restoration.markReady()
    }
  }, { immediate: true })
  onMounted(taxonomy.load)
  watch(cache.revision, () => taxonomy.load(true), { flush: "sync" })
  return {
    feedState, taxonomyState, parsed, filters, categories, tags,
    loadFeed: feed.loadNext, retryFeed: feed.retry, retryTaxonomy: taxonomy.retry,
  }
}

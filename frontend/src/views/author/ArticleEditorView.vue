<script setup lang="ts">
import { ref, watch } from "vue"
import { useRoute } from "vue-router"
import ArticleEditorSession from "@/components/editor/ArticleEditorSession.vue"
import { useAuthorRuntime, type AuthorRuntime } from "@/services/author-runtime"

const props = defineProps<{ readonly runtime?: AuthorRuntime }>()
const runtime = props.runtime ?? useAuthorRuntime()
const route = useRoute()
const sessionKey = ref(0)
let createdId: number | undefined
watch(() => route.params["id"], (next, previous) => {
  const savedNewArticle = previous === undefined && createdId !== undefined && next === String(createdId)
  if (!savedNewArticle) sessionKey.value++
  createdId = undefined
})
</script>

<template>
  <ArticleEditorSession :key="sessionKey" :runtime="runtime" @created="createdId = $event" @new-draft="sessionKey++" />
</template>

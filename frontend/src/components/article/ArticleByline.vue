<script setup lang="ts">
import { UserCircleIcon } from "@heroicons/vue/24/outline"
import { computed, ref } from "vue"
import { iamUrl } from "@/request/api/auth"
import type { ArticleAuthor } from "@/request/generated"

const props = defineProps<{ author: ArticleAuthor }>()
const avatar = computed(() => iamUrl(props.author.avatarUrl))
const failedAvatar = ref<string>()
</script>

<template>
  <span class="inline-flex min-w-0 items-center gap-2">
    <img v-if="avatar && avatar !== failedAvatar" :key="avatar" :src="avatar" alt="" width="24" height="24"
      referrerpolicy="no-referrer" loading="lazy" class="size-6 shrink-0 rounded-full object-cover" @error="failedAvatar = avatar" />
    <UserCircleIcon v-else class="size-6 shrink-0" aria-hidden="true" />
    <span class="sr-only">作者：</span>
    <span class="max-w-40 truncate" :title="author.nickname">{{ author.nickname.trim() || "作者" }}</span>
  </span>
</template>

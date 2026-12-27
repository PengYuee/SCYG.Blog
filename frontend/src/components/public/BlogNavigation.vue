<script setup lang="ts">
import { ArrowRightEndOnRectangleIcon, HomeIcon, UserCircleIcon } from "@heroicons/vue/24/outline"
import { computed, inject, ref } from "vue"
import { RouterLink, useRoute } from "vue-router"
import LogoutButton from "@/components/shared/LogoutButton.vue"
import { iamUrl, loginUrl } from "@/request/api/auth"
import { authSessionKey } from "@/services/auth-session"
import { authorAccess } from "@/services/author-access"

/** 公共导航所在的语义表面或固定 Hero 覆盖层。 */
type NavigationTone = "hero" | "overlay" | "surface"

/** 公共导航输入属性。 */
withDefaults(defineProps<{ readonly tone?: NavigationTone; readonly homeAction?: (() => void) | undefined; readonly homeCurrent?: boolean }>(), { tone: "surface" })

const authSession = inject(authSessionKey, null)
const route = useRoute()
const state = computed(() => authSession?.currentState())
const session = computed(() => state.value?.kind === "authenticated" ? state.value.session : undefined)
const entry = computed(() => authorAccess(session.value).entry)
const failedAvatar = ref<string>()
const avatar = computed(() => session.value && iamUrl(session.value.user.avatarUrl))
const login = computed(() => loginUrl(route.path === "/" || /^\/articles\/[1-9]\d*$/.test(route.path) ? route.fullPath : "/"))
</script>

<template>
  <nav class="public-navigation flex items-center gap-2" :class="`public-navigation--${tone}`" aria-label="主要导航">
    <button v-if="homeAction" type="button" class="navigation-link relative inline-flex min-h-11 items-center gap-2 rounded-[var(--radius-control)] px-4 text-sm font-semibold" :aria-current="homeCurrent ? 'page' : undefined" @click="homeAction"><HomeIcon class="size-5" aria-hidden="true" />主页</button>
    <RouterLink v-else to="/" class="navigation-link relative inline-flex min-h-11 items-center gap-2 rounded-[var(--radius-control)] px-4 text-sm font-semibold"><HomeIcon class="size-5" aria-hidden="true" />主页</RouterLink>
    <template v-if="session">
      <RouterLink v-if="entry" :to="{ name: entry }" class="navigation-link inline-flex min-h-11 items-center rounded-[var(--radius-control)] px-3 text-sm font-semibold">写作台</RouterLink>
      <a :href="iamUrl(session.settingsUrl)" class="navigation-link inline-flex min-h-11 items-center gap-2 rounded-[var(--radius-control)] px-2 text-sm font-semibold" title="个人设置">
        <img v-if="avatar && failedAvatar !== avatar" :key="avatar" :src="avatar" alt="" referrerpolicy="no-referrer" class="size-7 rounded-full object-cover" @error="failedAvatar = avatar" />
        <UserCircleIcon v-else class="size-7" aria-hidden="true" />
        <span class="hidden max-w-32 truncate md:inline">{{ session.user.nickname || "用户" }}</span>
        <span class="sr-only">个人设置</span>
      </a>
      <LogoutButton class="navigation-link min-h-11 rounded-[var(--radius-control)] px-2 text-sm font-semibold" />
    </template>
    <span v-else-if="state?.kind === 'restoring'" role="status" class="text-sm">确认登录中…</span>
    <button v-else-if="state?.kind === 'unavailable'" type="button" class="navigation-link min-h-11 px-2 text-sm" @click="authSession?.restore()">会话暂不可用，重试</button>
    <a v-else :href="login" class="navigation-link inline-flex min-h-11 items-center gap-2 rounded-[var(--radius-control)] px-4 text-sm font-semibold">
      <ArrowRightEndOnRectangleIcon class="size-5" aria-hidden="true" />
      {{ state?.kind === 'denied' ? '无访问权限，切换账号' : '登录' }}
    </a>
  </nav>
</template>

<style scoped>
.public-navigation--hero {
  padding: var(--space-1);
  border: var(--border-width) solid var(--color-hero-border);
  border-radius: var(--radius-round);
  background: var(--color-hero-surface);
  color: var(--color-hero-text);
  box-shadow: var(--shadow-card);
  backdrop-filter: blur(var(--space-3));
}
.public-navigation--overlay { color: var(--color-hero-text); }
.public-navigation--surface { color: var(--color-text-primary); }
.public-navigation--surface .navigation-link:hover { background: var(--color-surface-hover); }
.public-navigation--hero .navigation-link:hover { background: color-mix(in srgb, var(--color-hero-text) 10%, transparent); }
.public-navigation--hero .navigation-link:active { background: color-mix(in srgb, var(--color-hero-text) 16%, transparent); }
.public-navigation--overlay .navigation-link:hover { background: var(--color-hero-surface-hover); }
.public-navigation--overlay .navigation-link:active { background: var(--color-hero-surface-active); }
</style>

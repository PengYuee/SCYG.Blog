import type { RouteRecordRaw } from "vue-router"
import type { AuthorAccess } from "@/services/author-access"

declare module "vue-router" {
  interface RouteMeta {
    authorOnly?: boolean
    access?: keyof Omit<AuthorAccess, "entry">
  }
}

/** 作者域始终注册，由全局认证守卫控制访问。 */
export const authorRoutes: readonly RouteRecordRaw[] = [
  {
    path: "/author",
    name: "author",
    component: () => import("@/layouts/AuthorLayout.vue"),
    meta: { authorOnly: true, title: "写作台" },
    children: [
      {
        path: "articles",
        name: "author-articles",
        component: () => import("@/views/author/ArticleListView.vue"),
        meta: { title: "文章管理", access: "read" },
      },
      {
        path: "articles/:id",
        name: "author-article",
        component: () => import("@/views/author/ArticleView.vue"),
        meta: { title: "管理文章详情", access: "read" },
      },
      { path: "ai", name: "author-ai", component: () => import("@/views/author/AiWorkspaceView.vue"), meta: { title: "AI 工作台", access: "ai" } },
      { path: "ai/runs/:runId", name: "author-ai-run", component: () => import("@/views/author/AiRunPage.vue"), meta: { title: "AI 任务", access: "ai" } },
      {
        path: "articles/new",
        name: "author-article-new",
        component: () => import("@/views/author/ArticleEditorView.vue"),
        meta: { title: "新建文章", access: "create" },
      },
      {
        path: "articles/:id/edit",
        name: "author-article-edit",
        component: () => import("@/views/author/ArticleEditorView.vue"),
        meta: { title: "编辑文章", access: "edit" },
      },
      {
        path: "taxonomy",
        name: "author-taxonomy",
        component: () => import("@/views/author/TaxonomyView.vue"),
        meta: { title: "分类与标签", access: "taxonomy" },
      },
    ],
  },
]

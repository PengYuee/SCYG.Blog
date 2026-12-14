import { createMutationGuard } from "@/services/mutation-guard"
import { useApiServices, type ApiServices } from "@/request/api-services"
import { useAuthSession } from "@/services/auth-session"
import type { AuthState } from "@/stores/auth"
import { invalidateHomeFeed } from "@/stores/article-feed"

export type AuthorRuntime = ReturnType<typeof createAuthorRuntime>

export function useAuthorRuntime() {
  return createAuthorRuntime(useApiServices(), useAuthSession().currentState)
}

/** 为已认证作者页面创建真实 API 运行时。 */
export function createAuthorRuntime(services: ApiServices, currentState: () => AuthState) {
  return {
    articles: {
      detail: services.article.manageDetail,
      list: services.article.manageList,
      create: services.article.create,
      update: services.article.update,
      uploadImage: services.articleImage.uploadImage,
      deleteImage: services.articleImage.deleteImage,
    },
    taxonomy: {
      listArticleTypes: services.articleType.list,
      articleType: services.articleType.detail,
      tag: services.tag.detail,
      createArticleType: services.articleType.create,
      updateArticleType: services.articleType.update,
      deleteArticleType: services.articleType.delete,
      listTags: services.tag.list,
      createTag: services.tag.create,
      updateTag: services.tag.update,
      deleteTag: services.tag.delete,
    },
    guard: createMutationGuard(currentState, () => invalidateHomeFeed(services.article)),
  }
}

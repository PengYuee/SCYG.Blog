import type { ArticleType, Tag } from "@/types/taxonomy"

/** 上传成功且仍待文章提交的正文图片。 */
export type UploadedArticleImage = {
  /** 服务端图片标识，取消操作唯一使用此字段。 */ readonly id: string
  /** 可插入 Markdown 的远程图片地址。 */ readonly url: string
  /** 服务端兜底清理的 UTC 过期时间。 */ readonly expiresAt: string
}

/** 作者写入使用的版本化文章分类资源。 */
export type AuthorArticleType = ArticleType & {
  /** 当前资源版本，用于并发删除。 */ readonly version: number
}

/** 删除文章分类所需的最小并发控制目标。 */
export type ArticleTypeDeleteTarget = {
  /** 待删除的分类标识。 */ readonly id: number
  /** 待删除资源的当前版本。 */ readonly version: number
}

/** 作者写入使用的版本化标签资源。 */
export type AuthorTag = Tag & {
  /** 当前资源版本，用于并发删除。 */ readonly version: number
}

/** 删除标签所需的最小并发控制目标。 */
export type TagDeleteTarget = Pick<AuthorTag, "id" | "version">

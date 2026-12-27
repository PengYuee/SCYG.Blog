<script setup lang="ts">
import { MdEditor } from "md-editor-v3"
import "md-editor-v3/lib/style.css"
import { inject, useTemplateRef, watch } from "vue"
import { authorSuspendedKey } from "@/services/auth-session"
import type { ImageLifecycle } from "@/services/image-lifecycle"

// MdEditor 的内置弹窗挂在 body；受控正文和在途上传由外层保留。
const suspended = inject(authorSuspendedKey, null)
const authorLayout = suspended !== null
const editor = useTemplateRef("editor")

/** 富文本编辑器属性。 */
const props = defineProps<{
  readonly modelValue: string
  readonly images: Pick<ImageLifecycle, "upload" | "retainForCancel">
  readonly canUpload?: () => boolean
}>()
/** Markdown 模型更新事件。 */
const emit = defineEmits<{ "update:modelValue": [value: string]; uploadFailure: []; uploading: [busy: boolean] }>()
let batches = 0
let pendingFailure = false

// 暂停期间不启动提示的过期计时；换号后原工作区和该监听一起销毁。
watch(editor, instance => {
  if (!instance || !pendingFailure) return
  pendingFailure = false
  emit("uploadFailure")
}, { flush: "post" })

/** 上传图片成功后才把远程地址交给编辑器插入。 */
async function uploadImages(files: File[], callback: (urls: string[]) => void): Promise<void> {
  if (props.canUpload && !props.canUpload()) return
  const source = editor.value
  batches++
  emit("uploading", true)
  try {
    const results = await Promise.allSettled(files.map(file => props.images.upload(file)))
    const urls = results.flatMap(result => result.status === "fulfilled" ? [result.value] : [])
    // 回调只能写入发起上传的 MdEditor 实例。
    if (!source || source !== editor.value || suspended?.value || urls.length !== files.length) {
      props.images.retainForCancel(urls)
      if (editor.value && !suspended?.value) emit("uploadFailure")
      else pendingFailure = true
      return
    }
    callback(urls)
  } finally {
    batches--
    emit("uploading", batches > 0)
  }
}
</script>

<template>
  <MdEditor v-if="!suspended" ref="editor" :model-value="modelValue" language="zh-CN" preview-theme="github"
    :no-img-zoom-in="authorLayout" :on-upload-img="uploadImages" @update:model-value="$emit('update:modelValue', $event)" />
</template>

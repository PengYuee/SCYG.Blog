<script setup lang="ts">
import { MdEditor } from "md-editor-v3"
import "md-editor-v3/lib/style.css"
import type { ImageLifecycle } from "@/services/image-lifecycle"

/** 富文本编辑器属性。 */
const props = defineProps<{
  readonly modelValue: string
  readonly images: Pick<ImageLifecycle, "upload" | "retainForCancel">
  readonly canUpload?: () => boolean
}>()
/** Markdown 模型更新事件。 */
const emit = defineEmits<{ "update:modelValue": [value: string]; uploadFailure: []; uploading: [busy: boolean] }>()
let batches = 0

/** 上传图片成功后才把远程地址交给编辑器插入。 */
async function uploadImages(files: File[], callback: (urls: string[]) => void): Promise<void> {
  if (props.canUpload && !props.canUpload()) return
  batches++
  emit("uploading", true)
  try {
    const results = await Promise.allSettled(files.map(file => props.images.upload(file)))
    const urls = results.flatMap(result => result.status === "fulfilled" ? [result.value] : [])
    if (urls.length !== files.length) {
      props.images.retainForCancel(urls)
      emit("uploadFailure")
      return
    }
    callback(urls)
  } finally {
    batches--
    emit("uploading", batches > 0)
  }
}
</script>

<template><MdEditor :model-value="modelValue" language="zh-CN" preview-theme="github" :on-upload-img="uploadImages" @update:model-value="$emit('update:modelValue', $event)" /></template>

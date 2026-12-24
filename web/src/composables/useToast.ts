import { ref } from 'vue'

const toastMessage = ref('')
let toastTimer: number | undefined

// showToast 展示右下角轻提示并在 1.8 秒后自动消失。
// showToast displays a transient toast notification for 1.8 seconds.
export function showToast(msg: string) {
  toastMessage.value = msg
  if (toastTimer !== undefined) {
    window.clearTimeout(toastTimer)
  }
  toastTimer = window.setTimeout(() => {
    toastMessage.value = ''
  }, 1800)
}

// copyWithToast 复制文本到剪贴板并给出结果提示。
// copyWithToast copies text to the clipboard and triggers feedback toast.
export async function copyWithToast(val: string, label: string) {
  try {
    await navigator.clipboard.writeText(val)
    showToast(`已复制 ${label}`)
  } catch {
    showToast('复制失败，请检查浏览器权限')
  }
}

// useToast 暴露全局 toast 响应式状态与操作函数。
// useToast exposes the shared reactive toast state and helper functions.
export function useToast() {
  return { toastMessage, showToast, copyWithToast }
}

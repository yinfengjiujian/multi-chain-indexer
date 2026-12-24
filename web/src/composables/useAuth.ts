import { computed, ref } from 'vue'
import { fetchMe, loginRequest } from '@/services/api'
import { clearStoredToken, getStoredToken } from '@/services/http'

const currentUser = ref('')
const initialized = ref(false)
let initPromise: Promise<void> | null = null

// ensureAuthInitialized 仅执行一次本地 Token 有效性检查，供路由守卫安全等待。
// ensureAuthInitialized verifies any stored token once so router guards can await it safely.
export function ensureAuthInitialized(): Promise<void> {
  if (initialized.value) return Promise.resolve()
  if (initPromise) return initPromise
  initPromise = (async () => {
    if (getStoredToken()) {
      try {
        const me = await fetchMe()
        currentUser.value = me.username
      } catch {
        clearStoredToken()
        currentUser.value = ''
      }
    }
    initialized.value = true
  })()
  return initPromise
}

// useAuth 管理全局登录态单例（登录、登出、当前用户）。
// useAuth provides singleton authentication state and actions across views and guards.
export function useAuth() {
  const isAuthenticated = computed(() => Boolean(currentUser.value))

  async function signIn(username: string, password: string) {
    const res = await loginRequest(username.trim(), password)
    currentUser.value = res.username
    initialized.value = true
  }

  function signOut() {
    clearStoredToken()
    currentUser.value = ''
  }

  return {
    currentUser,
    isAuthenticated,
    signIn,
    signOut,
    ensureAuthInitialized,
  }
}

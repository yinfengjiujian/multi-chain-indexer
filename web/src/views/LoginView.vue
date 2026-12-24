<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuth } from '@/composables/useAuth'

const route = useRoute()
const router = useRouter()
const { signIn } = useAuth()

const username = ref('admin')
const password = ref('')
const busy = ref(false)
const errorMsg = ref('')

async function handleSubmit() {
  errorMsg.value = ''
  busy.value = true
  try {
    await signIn(username.value, password.value)
    const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/overview'
    await router.push(redirect)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="login-page">
    <div class="login-card">
      <div class="login-brand">
        <span class="brand-mark">MC</span>
        <h1>multi-chain-indexer</h1>
      </div>
      <p class="login-sub">多链数据索引平台 · 管理后台登录</p>

      <div v-if="errorMsg" class="error-box">{{ errorMsg }}</div>

      <form class="login-form" @submit.prevent="handleSubmit">
        <div class="field">
          <label for="loginUser">账号</label>
          <input id="loginUser" v-model="username" autocomplete="username" required />
        </div>
        <div class="field">
          <label for="loginPass">密码</label>
          <input
            id="loginPass"
            v-model="password"
            type="password"
            autocomplete="current-password"
            placeholder="请输入密码"
            required
          />
        </div>
        <button type="submit" class="primary" :disabled="busy">
          {{ busy ? '登录中...' : '登录控制台' }}
        </button>
      </form>

      <div class="login-tip">
        测试环境默认账号：<code>admin</code> / <code>admin123</code><br />
        可通过 <code>ADMIN_USER</code> / <code>ADMIN_PASS</code> 环境变量覆盖
      </div>
    </div>
  </div>
</template>

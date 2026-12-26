<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import { useAuth } from '@/composables/useAuth'
import { useIndexerData } from '@/composables/useIndexerData'

const route = useRoute()
const router = useRouter()
const { currentUser, signOut } = useAuth()
const {
  healthy,
  chains,
  activeNetwork,
  refreshing,
  globalError,
  autoRefresh,
  refreshAll,
  selectNetwork,
  setAutoRefresh,
  stopPolling,
} = useIndexerData()

const navItems = [
  { to: '/overview', label: '系统概览', icon: '📊' },
  { to: '/transfers', label: '转账流水', icon: '🔁' },
  { to: '/tasks', label: '任务与游标', icon: '🧩' },
  { to: '/watched-addresses', label: '监听地址', icon: '👁' },
  { to: '/backfill/rpc', label: '补历史 (RPC)', icon: '🕰' },
  { to: '/backfill/alchemy', label: '补历史 (API)', icon: '⚡' },
  { to: '/webhooks', label: 'Webhook 管理', icon: '🔔' },
  { to: '/dlq', label: '死信队列', icon: '🧯' },
  { to: '/sync-gaps', label: '同步缺口', icon: '🩹' },
  { to: '/wallet', label: '钱包演示', icon: '🦊' },
]

const pageTitle = computed(() => (route.meta.title as string) || '控制台')

async function handleRefresh() {
  const ok = await refreshAll()
  if (!ok) {
    await router.push({ name: 'login' })
  }
}

async function handleLogout() {
  stopPolling()
  signOut()
  await router.push({ name: 'login' })
}

async function handleNetworkChange(e: Event) {
  const next = (e.target as HTMLSelectElement).value
  const ok = await selectNetwork(next)
  if (!ok) {
    await router.push({ name: 'login' })
  }
}

function handleToggleAutoRefresh(e: Event) {
  setAutoRefresh((e.target as HTMLInputElement).checked)
}

onMounted(() => {
  void handleRefresh()
})

onBeforeUnmount(() => {
  stopPolling()
})
</script>

<template>
  <div class="layout">
    <aside class="sidebar">
      <div class="sidebar-brand">
        <span class="brand-mark">MC</span>
        <div>
          <strong>multi-chain-indexer</strong>
          <span>V2 多链索引控制台</span>
        </div>
      </div>

      <nav class="nav">
        <RouterLink
          v-for="item in navItems"
          :key="item.to"
          :to="item.to"
          class="nav-item"
          style="text-decoration: none"
          active-class="active"
        >
          <span>{{ item.icon }}</span>
          <span>{{ item.label }}</span>
        </RouterLink>
      </nav>

      <div class="sidebar-footer">
        <div class="user-chip">
          <span class="avatar">{{ currentUser.slice(0, 1).toUpperCase() }}</span>
          <span class="user-name">{{ currentUser }}</span>
        </div>
        <button class="mini-btn" @click="handleLogout">退出</button>
      </div>
    </aside>

    <div class="main-area">
      <header class="topbar">
        <div class="cell-inline" style="gap: 12px">
          <h2>{{ pageTitle }}</h2>
          <select
            v-if="chains.length > 0"
            :value="activeNetwork"
            aria-label="切换链网络"
            class="network-select"
            @change="handleNetworkChange"
          >
            <option v-for="c in chains" :key="c.network" :value="c.network">
              {{ c.active ? '●' : '○' }} {{ c.network }}（{{ c.active ? '采集中' : '历史只读' }}）
            </option>
          </select>
        </div>
        <div class="topbar-actions">
          <StatusBadge :variant="healthy ? 'ok' : healthy === false ? 'err' : 'muted'" dot>
            {{ healthy ? 'API 在线' : healthy === false ? 'API 离线' : '检查中' }}
          </StatusBadge>
          <label class="toggle">
            <input :checked="autoRefresh" type="checkbox" @change="handleToggleAutoRefresh" />
            自动刷新 (5s)
          </label>
          <a class="link-btn" href="/metrics" target="_blank" rel="noreferrer">/metrics</a>
          <button :disabled="refreshing" @click="handleRefresh">
            {{ refreshing ? '刷新中...' : '刷新' }}
          </button>
        </div>
      </header>

      <main class="content">
        <div v-if="globalError" class="error-box">请求失败：{{ globalError }}</div>
        <RouterView />
      </main>
    </div>
  </div>
</template>

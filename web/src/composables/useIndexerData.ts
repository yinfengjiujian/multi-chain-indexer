import { computed, ref } from 'vue'
import {
  fetchChains,
  fetchHealth,
  fetchStatus,
  fetchTasks,
  fetchTransfers,
  setActiveNetwork,
} from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { ChainItem, IndexStatus, TaskOverview, TransferItem } from '@/types/indexer'
import { useAuth } from './useAuth'

const NETWORK_STORAGE_KEY = 'mci_active_network'

const healthy = ref<boolean | null>(null)
const chains = ref<ChainItem[]>([])
const activeNetwork = ref<string>(localStorage.getItem(NETWORK_STORAGE_KEY) || '')
if (activeNetwork.value) {
  setActiveNetwork(activeNetwork.value)
}
const status = ref<IndexStatus | null>(null)
const tasks = ref<TaskOverview[]>([])
const sampleTransfers = ref<TransferItem[]>([])
const refreshing = ref(false)
const globalError = ref('')
const autoRefresh = ref(false)
const refreshTick = ref(0)

let pollTimer: number | undefined

// useIndexerData 共享健康状态、多链切换列表、同步状态、任务列表与自动刷新控制。
// useIndexerData shares health, chain switcher state, status, tasks, sample transfers, and polling across views.
export function useIndexerData() {
  const { signOut } = useAuth()

  const enabledTaskCount = computed(() => tasks.value.filter((t) => t.enabled).length)
  const totalReorgs = computed(() => tasks.value.reduce((acc, t) => acc + t.reorgEvents, 0))
  const activeChain = computed(() => chains.value.find((c) => c.network === activeNetwork.value) || null)

  async function refreshAll(): Promise<boolean> {
    refreshing.value = true
    globalError.value = ''
    try {
      // 先拉取全部可用网络（含数据库历史只读链），并确保当前选中网络有效。
      // Load all available networks first and keep activeNetwork pointing at a valid entry.
      const chainRes = await fetchChains()
      chains.value = chainRes.items ?? []
      if (chains.value.length > 0) {
        const exists = chains.value.some((c) => c.network === activeNetwork.value)
        if (!exists) {
          const fallback = chains.value.find((c) => c.isDefault) || chains.value[0]
          activeNetwork.value = fallback.network
          localStorage.setItem(NETWORK_STORAGE_KEY, activeNetwork.value)
        }
        setActiveNetwork(activeNetwork.value)
      }

      const [ok, st, taskRes, sample] = await Promise.all([
        fetchHealth().catch(() => false),
        fetchStatus(),
        fetchTasks(),
        fetchTransfers({ taskKey: '', address: '', token: '', limit: 50, cursor: null }),
      ])
      healthy.value = ok
      status.value = st
      tasks.value = taskRes.items ?? []
      sampleTransfers.value = sample.items ?? []
      refreshTick.value++
      return true
    } catch (err) {
      if (err instanceof UnauthorizedError) {
        stopPolling()
        signOut()
        return false
      }
      healthy.value = false
      globalError.value = err instanceof Error ? err.message : String(err)
      return true
    } finally {
      refreshing.value = false
    }
  }

  // selectNetwork 切换当前查看的链网络并立即刷新全站共享数据。
  // selectNetwork switches the active network and triggers a full refresh across views.
  async function selectNetwork(network: string): Promise<boolean> {
    activeNetwork.value = network
    localStorage.setItem(NETWORK_STORAGE_KEY, network)
    setActiveNetwork(network)
    return refreshAll()
  }

  function startPolling() {
    stopPolling()
    autoRefresh.value = true
    pollTimer = window.setInterval(() => {
      void refreshAll()
    }, 5000)
  }

  function stopPolling() {
    autoRefresh.value = false
    if (pollTimer !== undefined) {
      window.clearInterval(pollTimer)
      pollTimer = undefined
    }
  }

  function setAutoRefresh(enabled: boolean) {
    if (enabled) startPolling()
    else stopPolling()
  }

  return {
    healthy,
    chains,
    activeNetwork,
    activeChain,
    status,
    tasks,
    sampleTransfers,
    refreshing,
    globalError,
    autoRefresh,
    refreshTick,
    enabledTaskCount,
    totalReorgs,
    refreshAll,
    selectNetwork,
    setAutoRefresh,
    stopPolling,
  }
}

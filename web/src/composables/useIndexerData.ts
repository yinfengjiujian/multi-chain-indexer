import { computed, ref } from 'vue'
import { fetchHealth, fetchStatus, fetchTasks, fetchTransfers } from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { IndexStatus, TaskOverview, TransferItem } from '@/types/indexer'
import { useAuth } from './useAuth'

const healthy = ref<boolean | null>(null)
const status = ref<IndexStatus | null>(null)
const tasks = ref<TaskOverview[]>([])
const sampleTransfers = ref<TransferItem[]>([])
const refreshing = ref(false)
const globalError = ref('')
const autoRefresh = ref(false)
const refreshTick = ref(0)

let pollTimer: number | undefined

// useIndexerData 共享健康状态、同步状态、任务列表与自动刷新控制。
// useIndexerData shares health, status, tasks, sample transfers, and polling state across views.
export function useIndexerData() {
  const { signOut } = useAuth()

  const enabledTaskCount = computed(() => tasks.value.filter((t) => t.enabled).length)
  const totalReorgs = computed(() => tasks.value.reduce((acc, t) => acc + t.reorgEvents, 0))

  async function refreshAll(): Promise<boolean> {
    refreshing.value = true
    globalError.value = ''
    try {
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
    setAutoRefresh,
    stopPolling,
  }
}

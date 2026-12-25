<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import { useAuth } from '@/composables/useAuth'
import { useIndexerData } from '@/composables/useIndexerData'
import { useToast } from '@/composables/useToast'
import { fetchFailedEvents, updateFailedEventStatus } from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { FailedEvent } from '@/types/indexer'
import { shortHash, txExplorerUrl } from '@/utils/format'

const router = useRouter()
const { signOut } = useAuth()
const { refreshTick } = useIndexerData()
const { showToast, copyWithToast } = useToast()

const items = ref<FailedEvent[]>([])
const statusFilter = ref('')
const loading = ref(false)
const errorMsg = ref('')
const detailRow = ref<FailedEvent | null>(null)

async function handleAuthOrError(err: unknown) {
  if (err instanceof UnauthorizedError) {
    signOut()
    await router.push({ name: 'login' })
    return
  }
  errorMsg.value = err instanceof Error ? err.message : String(err)
}

async function loadList() {
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await fetchFailedEvents(statusFilter.value, 50)
    items.value = res.items ?? []
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    loading.value = false
  }
}

async function setStatus(row: FailedEvent, status: 'open' | 'ignored' | 'replayed') {
  errorMsg.value = ''
  try {
    await updateFailedEventStatus(row.id, status)
    showToast(`死信 #${row.id} 已标记为 ${status}`)
    await loadList()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

function badgeVariant(status: string): 'ok' | 'err' | 'muted' | 'token' | 'nft' {
  if (status === 'replayed') return 'ok'
  if (status === 'open') return 'err'
  return 'muted'
}

watch(refreshTick, () => {
  void loadList()
})

onMounted(() => {
  void loadList()
})
</script>

<template>
  <div v-if="errorMsg" class="error-box">操作失败：{{ errorMsg }}</div>

  <section class="card table-card">
    <div class="panel-head" style="padding: 14px 16px 0">
      <h3 class="panel-title">死信队列 failed_events（共 {{ items.length }} 条）</h3>
      <div class="cell-inline">
        <select v-model="statusFilter" @change="loadList">
          <option value="">全部状态</option>
          <option value="open">open（待处理）</option>
          <option value="ignored">ignored（已忽略）</option>
          <option value="replayed">replayed（已重放）</option>
        </select>
      </div>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>任务</th>
            <th>区块 / 交易</th>
            <th>解码器</th>
            <th>状态</th>
            <th>重试</th>
            <th>错误信息</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && items.length === 0">
            <td colspan="8" class="empty">当前无异常死信记录</td>
          </tr>
          <tr v-for="row in items" :key="row.id">
            <td class="mono">{{ row.id }}</td>
            <td class="mono">{{ row.taskKey }}</td>
            <td class="mono">
              {{ row.blockNumber }} ·
              <a class="ext-link" :href="txExplorerUrl(row.txHash)" target="_blank" rel="noreferrer">
                {{ shortHash(row.txHash, 6, 4) }} ↗
              </a>
            </td>
            <td class="mono">{{ row.decoderName }}@{{ row.decoderVersion }}</td>
            <td>
              <StatusBadge :variant="badgeVariant(row.status)">{{ row.status }}</StatusBadge>
            </td>
            <td class="mono">{{ row.retryCount }}</td>
            <td style="max-width: 240px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap" :title="row.errorMessage">
              {{ row.errorMessage }}
            </td>
            <td>
              <span class="cell-inline">
                <button type="button" class="mini-btn" @click="detailRow = row">详情</button>
                <button v-if="row.status !== 'ignored'" type="button" class="mini-btn" @click="setStatus(row, 'ignored')">
                  忽略
                </button>
                <button v-if="row.status !== 'open'" type="button" class="mini-btn" @click="setStatus(row, 'open')">
                  重开
                </button>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>

  <div v-if="detailRow" class="drawer-mask" @click.self="detailRow = null">
    <div class="drawer">
      <div class="panel-head">
        <h3 class="panel-title">死信详情 #{{ detailRow.id }}</h3>
        <button class="mini-btn" @click="detailRow = null">关闭</button>
      </div>
      <div class="drawer-row">
        <span class="drawer-label">任务 / 区块 / 事件序号</span>
        <span class="drawer-val mono">{{ detailRow.taskKey }} · #{{ detailRow.blockNumber }} · eventIndex={{ detailRow.eventIndex }}</span>
      </div>
      <div class="drawer-row">
        <span class="drawer-label">交易哈希</span>
        <span class="drawer-val mono">{{ detailRow.txHash }}</span>
      </div>
      <div class="drawer-row">
        <span class="drawer-label">错误信息</span>
        <span class="drawer-val" style="color: #b91c1c">{{ detailRow.errorMessage }}</span>
      </div>
      <div class="drawer-row" style="border-bottom: none">
        <span class="drawer-label">原始事件快照 (rawPayload)</span>
        <pre class="mono" style="background: #f8fafc; padding: 10px; border-radius: 6px; overflow: auto; font-size: 12px; max-height: 260px">{{ detailRow.rawPayload }}</pre>
        <button class="mini-btn" style="align-self: flex-start; margin-top: 6px" @click="copyWithToast(detailRow.rawPayload, '原始载荷')">
          复制载荷
        </button>
      </div>
    </div>
  </div>
</template>

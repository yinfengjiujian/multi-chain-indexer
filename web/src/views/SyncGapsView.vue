<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import { useAuth } from '@/composables/useAuth'
import { useIndexerData } from '@/composables/useIndexerData'
import { useToast } from '@/composables/useToast'
import { fetchSyncGaps, updateSyncGapStatus } from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { SyncGap } from '@/types/indexer'

const router = useRouter()
const { signOut } = useAuth()
const { refreshTick } = useIndexerData()
const { showToast, copyWithToast } = useToast()

const items = ref<SyncGap[]>([])
const statusFilter = ref('')
const loading = ref(false)
const errorMsg = ref('')

// handleAuthOrError 统一处理未登录跳转与可读错误消息展示。
// handleAuthOrError redirects to login on 401 and displays readable errors otherwise.
async function handleAuthOrError(err: unknown) {
  if (err instanceof UnauthorizedError) {
    signOut()
    await router.push({ name: 'login' })
    return
  }
  errorMsg.value = err instanceof Error ? err.message : String(err)
}

// loadList 按当前状态筛选加载同步缺口列表。
// loadList fetches sync gaps using the active status filter.
async function loadList() {
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await fetchSyncGaps(statusFilter.value, 100)
    items.value = res.items ?? []
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    loading.value = false
  }
}

// setStatus 更新单条同步缺口状态并刷新列表。
// setStatus transitions a sync gap lifecycle status and reloads the table.
async function setStatus(row: SyncGap, status: SyncGap['status']) {
  errorMsg.value = ''
  try {
    await updateSyncGapStatus(row.id, status, row.backfillJobId)
    showToast(`缺口 #${row.id} 已标记为 ${status}`)
    await loadList()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

// blockCount 计算缺口覆盖的闭区间区块总数。
// blockCount returns the inclusive number of blocks covered by a gap.
function blockCount(row: SyncGap): number {
  return row.toHeight >= row.fromHeight ? row.toHeight - row.fromHeight + 1 : 0
}

// badgeVariant 将缺口状态映射到统一状态标签样式。
// badgeVariant maps a sync gap status to a StatusBadge color variant.
function badgeVariant(status: SyncGap['status']): 'ok' | 'err' | 'muted' | 'token' | 'nft' {
  if (status === 'resolved') return 'ok'
  if (status === 'open') return 'err'
  if (status === 'backfilling') return 'token'
  return 'muted'
}

// formatTime 将 ISO 时间字符串格式化为本地可读时间。
// formatTime formats an ISO timestamp into a local readable string.
function formatTime(iso: string): string {
  if (!iso) return '-'
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString()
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
      <h3 class="panel-title">同步缺口 sync_gap（共 {{ items.length }} 条）</h3>
      <div class="cell-inline">
        <select v-model="statusFilter" @change="loadList">
          <option value="">全部状态</option>
          <option value="open">open（待补齐）</option>
          <option value="backfilling">backfilling（回填中）</option>
          <option value="resolved">resolved（已补齐）</option>
          <option value="ignored">ignored（已忽略）</option>
        </select>
      </div>
    </div>
    <p style="margin: 8px 16px 0; color: #64748b; font-size: 13px">
      当所有 RPC 节点均已裁剪历史（如 EIP-4444）且策略设为 <code>skip_and_record</code> 时，系统会在此登记待补区块区间。
    </p>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>区块区间</th>
            <th>块数</th>
            <th>状态</th>
            <th>关联回填任务</th>
            <th>原因摘要</th>
            <th>更新时间</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && items.length === 0">
            <td colspan="8" class="empty">当前无区块同步缺口记录</td>
          </tr>
          <tr v-for="row in items" :key="row.id">
            <td class="mono">{{ row.id }}</td>
            <td class="mono">
              {{ row.fromHeight }} ~ {{ row.toHeight }}
              <button
                type="button"
                class="mini-btn"
                style="margin-left: 6px"
                @click="copyWithToast(`${row.fromHeight}-${row.toHeight}`, '区块区间')"
              >
                复制
              </button>
            </td>
            <td class="mono">{{ blockCount(row) }}</td>
            <td>
              <StatusBadge :variant="badgeVariant(row.status)">{{ row.status }}</StatusBadge>
            </td>
            <td class="mono">{{ row.backfillJobId ? `#${row.backfillJobId}` : '-' }}</td>
            <td
              style="max-width: 260px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap"
              :title="row.reason"
            >
              {{ row.reason || '-' }}
            </td>
            <td class="mono">{{ formatTime(row.updatedAt) }}</td>
            <td>
              <span class="cell-inline">
                <button
                  v-if="row.status === 'open'"
                  type="button"
                  class="mini-btn"
                  @click="setStatus(row, 'backfilling')"
                >
                  回填中
                </button>
                <button
                  v-if="row.status !== 'resolved'"
                  type="button"
                  class="mini-btn"
                  @click="setStatus(row, 'resolved')"
                >
                  已补齐
                </button>
                <button
                  v-if="row.status !== 'ignored'"
                  type="button"
                  class="mini-btn"
                  @click="setStatus(row, 'ignored')"
                >
                  忽略
                </button>
                <button
                  v-if="row.status !== 'open'"
                  type="button"
                  class="mini-btn"
                  @click="setStatus(row, 'open')"
                >
                  重开
                </button>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

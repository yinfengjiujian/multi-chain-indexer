<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import TransferDetailDrawer from '@/components/TransferDetailDrawer.vue'
import { useAuth } from '@/composables/useAuth'
import { useIndexerData } from '@/composables/useIndexerData'
import { useToast } from '@/composables/useToast'
import { fetchTransfers } from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { KeysetCursor, TransferItem } from '@/types/indexer'
import { formatTokenAmount, shortHash, txExplorerUrl } from '@/utils/format'

const route = useRoute()
const router = useRouter()
const { signOut } = useAuth()
const { status, tasks, refreshTick } = useIndexerData()
const { copyWithToast } = useToast()

const taskKey = ref(typeof route.query.task_key === 'string' ? route.query.task_key : '')
const address = ref(typeof route.query.address === 'string' ? route.query.address : '')
const token = ref(typeof route.query.token === 'string' ? route.query.token : '')
const limit = ref(20)

const items = ref<TransferItem[]>([])
const selectedRow = ref<TransferItem | null>(null)
const loading = ref(false)
const errorMsg = ref('')

// Keyset 游标历史栈，支持上一页 / 下一页 / 首页。
// Keyset cursor stack for previous, next, and first-page navigation.
const cursorStack = ref<(KeysetCursor | null)[]>([null])
const nextCursor = ref<KeysetCursor | null>(null)
const pageNumber = computed(() => cursorStack.value.length)

async function loadPage() {
  loading.value = true
  errorMsg.value = ''
  try {
    const activeCursor = cursorStack.value[cursorStack.value.length - 1]
    const page = await fetchTransfers({
      taskKey: taskKey.value,
      address: address.value,
      token: token.value,
      limit: limit.value,
      cursor: activeCursor,
    })
    items.value = page.items ?? []
    if (
      page.count === limit.value &&
      page.nextCursorBlock !== undefined &&
      page.nextCursorId !== undefined
    ) {
      nextCursor.value = { block: page.nextCursorBlock, id: page.nextCursorId }
    } else {
      nextCursor.value = null
    }
  } catch (err) {
    if (err instanceof UnauthorizedError) {
      signOut()
      await router.push({ name: 'login' })
      return
    }
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    loading.value = false
  }
}

function applyFilters() {
  cursorStack.value = [null]
  nextCursor.value = null
  void loadPage()
}

function pivotAddress(addr: string) {
  address.value = addr
  token.value = ''
  selectedRow.value = null
  applyFilters()
}

function pivotToken(addr: string) {
  token.value = addr
  address.value = ''
  selectedRow.value = null
  applyFilters()
}

function goNext() {
  if (!nextCursor.value) return
  cursorStack.value = [...cursorStack.value, nextCursor.value]
  void loadPage()
}

function goPrev() {
  if (cursorStack.value.length <= 1) return
  cursorStack.value = cursorStack.value.slice(0, -1)
  void loadPage()
}

function goFirst() {
  if (cursorStack.value.length === 1) return
  cursorStack.value = [null]
  void loadPage()
}

// 顶部点击“刷新”或自动轮询触发时，同步刷新当前页流水。
// Reload the current transfer page whenever the shared refreshTick increments.
watch(refreshTick, () => {
  void loadPage()
})

watch(
  () => route.query,
  (q) => {
    taskKey.value = typeof q.task_key === 'string' ? q.task_key : ''
    address.value = typeof q.address === 'string' ? q.address : ''
    token.value = typeof q.token === 'string' ? q.token : ''
    applyFilters()
  },
)

onMounted(() => {
  void loadPage()
})
</script>

<template>
  <form class="card filters" @submit.prevent="applyFilters">
    <div class="field">
      <label for="taskKey">任务筛选 (task_key)</label>
      <select id="taskKey" v-model="taskKey" @change="applyFilters">
        <option value="">全部任务</option>
        <option v-for="t in tasks" :key="t.taskKey" :value="t.taskKey">{{ t.taskKey }}</option>
      </select>
    </div>
    <div class="field">
      <label for="address">参与地址 (from / to)</label>
      <input id="address" v-model="address" placeholder="0x... / T...（留空查全部）" />
    </div>
    <div class="field">
      <label for="token">代币 / NFT 合约地址</label>
      <input id="token" v-model="token" placeholder="0x... / T...（留空查全部）" />
    </div>
    <div class="field">
      <label for="limit">每页条数</label>
      <select id="limit" v-model.number="limit" @change="applyFilters">
        <option :value="10">10</option>
        <option :value="20">20</option>
        <option :value="50">50</option>
      </select>
    </div>
    <button type="submit" class="primary" :disabled="loading">查询</button>
  </form>

  <div v-if="errorMsg" class="error-box">请求失败：{{ errorMsg }}</div>

  <section class="card table-card">
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>区块</th>
            <th>类型</th>
            <th>命中任务</th>
            <th>交易哈希</th>
            <th>合约地址</th>
            <th>转出 → 转入</th>
            <th>金额 / 数量</th>
            <th>日志序号</th>
            <th>解码器</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && items.length === 0">
            <td colspan="10" class="empty">暂无匹配转账记录</td>
          </tr>
          <tr v-for="row in items" :key="row.id" class="clickable" @click="selectedRow = row">
            <td class="mono">{{ row.id }}</td>
            <td class="mono">{{ row.blockHeight }}</td>
            <td>
              <StatusBadge :variant="row.transferType === 'NFT' ? 'nft' : row.transferType === 'NATIVE' ? 'ok' : 'token'">
                {{ row.transferType }}
              </StatusBadge>
            </td>
            <td class="mono">{{ row.taskKeys?.join('、') || row.taskKey }}</td>
            <td class="mono" @click.stop>
              <span class="cell-inline">
                <a class="ext-link" :href="txExplorerUrl(row.txHash, status?.network)" target="_blank" rel="noreferrer">
                  {{ shortHash(row.txHash, 8, 6) }} ↗
                </a>
                <button type="button" class="mini-btn" @click="copyWithToast(row.txHash, '交易哈希')">复制</button>
              </span>
            </td>
            <td class="mono" @click.stop>
              <span class="pivot-link" title="点击按该合约筛选" @click="pivotToken(row.tokenAddress)">
                {{ row.tokenSymbol || shortHash(row.tokenAddress, 6, 4) }}
              </span>
            </td>
            <td class="mono" @click.stop>
              <span class="cell-inline">
                <span class="pivot-link" title="点击反查发送方" @click="pivotAddress(row.fromAddress)">
                  {{ shortHash(row.fromAddress, 6, 4) }}
                </span>
                <span>→</span>
                <span class="pivot-link" title="点击反查接收方" @click="pivotAddress(row.toAddress)">
                  {{ shortHash(row.toAddress, 6, 4) }}
                </span>
              </span>
            </td>
            <td class="mono amount" :title="row.amountRaw">
              {{ row.tokenDecimals ? formatTokenAmount(row.amountRaw, row.tokenDecimals, row.tokenSymbol) : row.amountRaw }}
            </td>
            <td class="mono">{{ row.eventIndex }}</td>
            <td class="mono">{{ row.decoderName }}@{{ row.decoderVersion }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="pager">
      <div>
        第 <strong>{{ pageNumber }}</strong> 页 · 本页 {{ items.length }} 条
        <span v-if="nextCursor" class="mono">· nextCursor=({{ nextCursor.block }}, {{ nextCursor.id }})</span>
      </div>
      <div class="pager-actions">
        <button :disabled="loading || pageNumber === 1" @click="goFirst">首页</button>
        <button :disabled="loading || pageNumber === 1" @click="goPrev">上一页</button>
        <button :disabled="loading || !nextCursor" @click="goNext">下一页</button>
      </div>
    </div>
  </section>

  <TransferDetailDrawer
    :row="selectedRow"
    :network="status?.network"
    @close="selectedRow = null"
    @filter-address="pivotAddress"
    @filter-token="pivotToken"
  />
</template>

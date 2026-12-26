<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import { useAuth } from '@/composables/useAuth'
import { useIndexerData } from '@/composables/useIndexerData'
import { useToast } from '@/composables/useToast'
import {
  cancelBackfillJob,
  createBackfillJob,
  fetchBackfillConfig,
  fetchBackfillJobs,
  fetchWatchedAddresses,
} from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { BackfillConfig, BackfillJob, WatchedAddress } from '@/types/indexer'

const router = useRouter()
const { signOut } = useAuth()
const { refreshTick, tasks } = useIndexerData()
const { showToast } = useToast()

const cfg = ref<BackfillConfig | null>(null)
const rangeMode = ref<'height' | 'time'>('time')
const addressesText = ref('')
const watchedList = ref<WatchedAddress[]>([])
const fromHeight = ref('')
const toHeight = ref('')
const fromTime = ref('')
const toTime = ref('')
const selectedCats = ref<string[]>(['erc20', 'erc721'])
const taskKey = ref('backfill_rpc')

const jobs = ref<BackfillJob[]>([])
const loading = ref(false)
const submitting = ref(false)
const errorMsg = ref('')

// 按链家族动态生成可选资产类别（EVM / TRON / Solana），避免前端写死单链协议。
// Derive selectable asset categories dynamically from chainType.
const categoryOptions = computed(() => {
  switch (cfg.value?.chainType) {
    case 'tron':
      return [
        { key: 'trc20', label: 'TRC-20 代币' },
        { key: 'trx', label: '原生 TRX' },
      ]
    case 'solana':
      return [
        { key: 'spl', label: 'SPL Token' },
        { key: 'sol', label: '原生 SOL' },
      ]
    default:
      return [
        { key: 'erc20', label: 'ERC-20 代币' },
        { key: 'erc721', label: 'ERC-721 NFT' },
        { key: 'native', label: '原生 ETH（较慢，建议小区间）' },
      ]
  }
})

async function handleAuthOrError(err: unknown) {
  if (err instanceof UnauthorizedError) {
    signOut()
    await router.push({ name: 'login' })
    return
  }
  errorMsg.value = err instanceof Error ? err.message : String(err)
}

async function loadData() {
  loading.value = true
  errorMsg.value = ''
  try {
    const [cfgRes, jobRes, waRes] = await Promise.all([
      fetchBackfillConfig(),
      fetchBackfillJobs('rpc_range'),
      fetchWatchedAddresses(),
    ])
    const prevChain = cfg.value?.chainType
    cfg.value = cfgRes
    if (prevChain !== cfgRes.chainType) {
      if (cfgRes.chainType === 'tron') selectedCats.value = ['trc20']
      else if (cfgRes.chainType === 'solana') selectedCats.value = ['spl']
      else selectedCats.value = ['erc20', 'erc721']
    }
    jobs.value = jobRes.items ?? []
    watchedList.value = waRes.items ?? []
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    loading.value = false
  }
}

function importWatchedAddresses() {
  const active = watchedList.value.filter((w) => w.enabled).map((w) => w.address)
  if (active.length === 0) {
    showToast('监听地址列表中暂无启用地址')
    return
  }
  addressesText.value = active.join('\n')
  showToast(`已导入 ${active.length} 个启用监听地址`)
}

async function handleSubmit() {
  const addresses = addressesText.value
    .split(/[\n,\s]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  if (addresses.length === 0) {
    errorMsg.value = '请至少填写一个目标地址'
    return
  }
  const categories = [...selectedCats.value]
  if (categories.length === 0) {
    errorMsg.value = '请至少选择一种资产类别'
    return
  }

  const payload: Parameters<typeof createBackfillJob>[0] = {
    mode: 'rpc_range',
    taskKey: taskKey.value.trim() || 'backfill_rpc',
    addresses,
    categories,
  }
  if (rangeMode.value === 'height') {
    const fh = Number(fromHeight.value || 0)
    const th = Number(toHeight.value || 0)
    if (Number.isNaN(fh) || Number.isNaN(th) || fh < 0 || th < 0) {
      errorMsg.value = '区块高度必须为非负整数'
      return
    }
    if (th > 0 && fh > th) {
      errorMsg.value = '起始区块不能大于结束区块'
      return
    }
    payload.fromHeight = fh
    payload.toHeight = th
  } else {
    if (!fromTime.value) {
      errorMsg.value = '按时间补齐时请填写起始时间'
      return
    }
    payload.fromTime = new Date(fromTime.value).toISOString()
    if (toTime.value) {
      payload.toTime = new Date(toTime.value).toISOString()
    }
  }

  submitting.value = true
  errorMsg.value = ''
  try {
    await createBackfillJob(payload)
    showToast('RPC 区间回填任务已创建，后台 Worker 将分片执行（不影响主游标）')
    await loadData()
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    submitting.value = false
  }
}

async function handleCancel(id: number) {
  errorMsg.value = ''
  try {
    await cancelBackfillJob(id)
    showToast(`任务 #${id} 已取消`)
    await loadData()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

function progressText(j: BackfillJob): string {
  if (j.toHeight === 0) return j.currentHeight ? `当前 ${j.currentHeight}` : '待解析区间'
  const total = Math.max(1, j.toHeight - j.fromHeight + 1)
  const done = j.currentHeight >= j.fromHeight ? Math.min(total, j.currentHeight - j.fromHeight + 1) : 0
  return `${Math.round((done / total) * 100)}% (${j.currentHeight || j.fromHeight}/${j.toHeight})`
}

function statusVariant(status: string): 'ok' | 'err' | 'muted' | 'token' | 'nft' {
  if (status === 'completed') return 'ok'
  if (status === 'failed') return 'err'
  if (status === 'running') return 'token'
  return 'muted'
}

watch(refreshTick, () => {
  void loadData()
})

onMounted(() => {
  void loadData()
})
</script>

<template>
  <section class="card" style="padding: 14px 18px; margin-bottom: 14px; font-size: 13px; line-height: 1.6">
    <strong>方案一说明 · 标准 RPC 区间补历史（零第三方依赖）</strong>
    <div style="color: var(--muted); margin-top: 4px">
      适用于补齐<strong>明确区块高度区间或某段起止时间</strong>内的漏数据。选择「按起止时间」时，后台会通过二分查找自动换算为对应区块高度（仅约 24 次区块头查询），再分片扫描并幂等写入同一批业务表，<strong>绝不回退或影响主实时游标 indexer_cursor</strong>。
    </div>
  </section>

  <form class="card" style="padding: 16px 18px; margin-bottom: 14px" @submit.prevent="handleSubmit">
    <div class="panel-head" style="margin-bottom: 10px">
      <h3 class="panel-title">创建 RPC 区间回填任务</h3>
      <button type="button" class="mini-btn" @click="importWatchedAddresses">从「监听地址」一键导入启用地址</button>
    </div>

    <div class="field" style="margin-bottom: 12px">
      <label for="rpcAddrs">目标地址集合（每行一个，或用逗号 / 空格分隔）</label>
      <textarea
        id="rpcAddrs"
        v-model="addressesText"
        rows="3"
        class="mono"
        placeholder="0x1111...&#10;0x2222..."
        style="width: 100%; padding: 8px 10px; border: 1px solid var(--border); border-radius: 6px; font-size: 12px; background: var(--bg); color: var(--text)"
      />
    </div>

    <div style="display: flex; flex-wrap: wrap; gap: 12px; align-items: flex-end; margin-bottom: 12px">
      <div class="field" style="min-width: 150px">
        <label for="rangeMode">区间指定方式</label>
        <select id="rangeMode" v-model="rangeMode">
          <option value="time">按起止时间（推荐）</option>
          <option value="height">按区块高度</option>
        </select>
      </div>

      <template v-if="rangeMode === 'height'">
        <div class="field" style="min-width: 160px">
          <label for="fh">起始区块高度</label>
          <input id="fh" v-model="fromHeight" type="number" min="0" placeholder="例如：12403000" />
        </div>
        <div class="field" style="min-width: 160px">
          <label for="th">结束区块高度（0=最新块）</label>
          <input id="th" v-model="toHeight" type="number" min="0" placeholder="例如：12403500" />
        </div>
      </template>

      <template v-else>
        <div class="field" style="min-width: 210px">
          <label for="ft">起始时间（本地时间，自动转 UTC）</label>
          <input id="ft" v-model="fromTime" type="datetime-local" />
        </div>
        <div class="field" style="min-width: 210px">
          <label for="tt">终止时间（留空=当前最新块）</label>
          <input id="tt" v-model="toTime" type="datetime-local" />
        </div>
      </template>

      <div class="field" style="min-width: 190px">
        <label for="rpcTaskKey">写入任务标识 (task_key)</label>
        <input id="rpcTaskKey" v-model="taskKey" list="liveTaskKeys" placeholder="backfill_rpc" />
        <datalist id="liveTaskKeys">
          <option value="backfill_rpc" />
          <option v-for="t in tasks" :key="t.taskKey" :value="t.taskKey" />
        </datalist>
      </div>
    </div>

    <div
      style="margin-bottom: 12px; padding: 10px 12px; border-radius: 8px; background: rgba(16, 185, 129, 0.1); border: 1px solid rgba(52, 211, 153, 0.35); color: #a7f3d0; font-size: 12.5px; line-height: 1.55"
    >
      <div>
        <strong>✓ 已开启自动去重：</strong>入库前会自动按 <code>(tx_hash, event_index)</code> 与所有实时任务已扫数据比对，<strong>同一笔交易不会重复存储</strong>。保持 <code>backfill_rpc</code> 即可清晰追溯来源；也可一键选择对应实时任务名：
      </div>
      <div v-if="tasks.length" style="margin-top: 8px; display: flex; flex-wrap: wrap; gap: 6px">
        <button type="button" class="mini-btn" @click="taskKey = 'backfill_rpc'">backfill_rpc（推荐追溯）</button>
        <button
          v-for="t in tasks"
          :key="t.taskKey"
          type="button"
          class="mini-btn"
          @click="taskKey = t.taskKey"
        >
          {{ t.taskKey }}
        </button>
      </div>
    </div>

    <div style="display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 12px">
      <div class="cell-inline" style="gap: 16px; font-size: 13px">
        <label v-for="opt in categoryOptions" :key="opt.key" class="toggle">
          <input v-model="selectedCats" :value="opt.key" type="checkbox" />
          {{ opt.label }}
        </label>
      </div>
      <button type="submit" class="primary" :disabled="submitting">
        {{ submitting ? '创建中...' : '启动 RPC 区间补历史' }}
      </button>
    </div>
  </form>

  <div v-if="errorMsg" class="error-box">操作失败：{{ errorMsg }}</div>

  <section class="card table-card">
    <div class="panel-head" style="padding: 14px 16px 0">
      <h3 class="panel-title">RPC 回填任务列表（共 {{ jobs.length }} 条）</h3>
      <span style="font-size: 12px; color: var(--muted)">重启进程后可断点续补</span>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>状态</th>
            <th>地址数</th>
            <th>类别</th>
            <th>区块区间</th>
            <th>进度</th>
            <th>已补条数</th>
            <th>错误信息</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && jobs.length === 0">
            <td colspan="9" class="empty">暂无 RPC 区间回填任务</td>
          </tr>
          <tr v-for="j in jobs" :key="j.id">
            <td class="mono">{{ j.id }}</td>
            <td><StatusBadge :variant="statusVariant(j.status)">{{ j.status }}</StatusBadge></td>
            <td class="mono" :title="(j.addresses || []).join('\n')">{{ (j.addresses || []).length }}</td>
            <td class="mono">{{ (j.categories || []).join(', ') }}</td>
            <td class="mono">{{ j.fromHeight }} → {{ j.toHeight || 'latest' }}</td>
            <td class="mono">{{ progressText(j) }}</td>
            <td class="mono">{{ j.insertedCount }}</td>
            <td style="max-width: 220px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap" :title="j.lastError">
              {{ j.lastError || '-' }}
            </td>
            <td>
              <span class="cell-inline">
                <button
                  type="button"
                  class="mini-btn"
                  @click="router.push({ path: '/transfers', query: { task_key: j.taskKey } })"
                >
                  查看流水
                </button>
                <button
                  v-if="j.status === 'pending' || j.status === 'running'"
                  type="button"
                  class="mini-btn"
                  style="color: #b91c1c"
                  @click="handleCancel(j.id)"
                >
                  取消
                </button>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

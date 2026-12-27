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
const { refreshTick } = useIndexerData()
const { showToast } = useToast()

const cfg = ref<BackfillConfig | null>(null)
const watchedList = ref<WatchedAddress[]>([])
const addressesText = ref('')
const fromHeight = ref('0')
const toHeight = ref('0')
const isTRON = computed(() => cfg.value?.chainType === 'tron')
const isSolana = computed(() => cfg.value?.chainType === 'solana')
const activeMode = computed<'alchemy' | 'trongrid' | 'helius'>(() => {
  if (isTRON.value) return 'trongrid'
  if (isSolana.value) return 'helius'
  return 'alchemy'
})
const providerReady = computed(() => {
  if (!cfg.value) return false
  if (isTRON.value) return Boolean(cfg.value.providers?.includes('trongrid'))
  if (isSolana.value) return Boolean(cfg.value.providers?.includes('helius'))
  return Boolean(cfg.value.alchemyReady || cfg.value.providers?.includes('alchemy'))
})
const providerTitle = computed(() => {
  if (isTRON.value) return 'TronGrid'
  if (isSolana.value) return 'Helius'
  return 'Alchemy'
})
const taskKey = ref('backfill_alchemy')
const catExternal = ref(true)
const catInternal = ref(true)
const catERC20 = ref(true)
const catERC721 = ref(true)
const catTRX = ref(true)
const catTRC20 = ref(true)
const catSOL = ref(true)
const catSPL = ref(true)

const jobs = ref<BackfillJob[]>([])
const loading = ref(false)
const submitting = ref(false)
const errorMsg = ref('')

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
    const cfgRes = await fetchBackfillConfig()
    const prevChain = cfg.value?.chainType
    cfg.value = cfgRes
    const mode: 'alchemy' | 'trongrid' | 'helius' =
      cfgRes.chainType === 'tron' ? 'trongrid' : cfgRes.chainType === 'solana' ? 'helius' : 'alchemy'
    if (prevChain !== cfgRes.chainType) {
      taskKey.value = `backfill_${mode}`
    }
    const [jobRes, waRes] = await Promise.all([
      fetchBackfillJobs(mode),
      fetchWatchedAddresses(),
    ])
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
  const categories: string[] = []
  if (isTRON.value) {
    if (catTRX.value) categories.push('trx')
    if (catTRC20.value) categories.push('trc20')
  } else if (isSolana.value) {
    if (catSOL.value) categories.push('sol')
    if (catSPL.value) categories.push('spl')
  } else {
    if (catExternal.value) categories.push('external')
    if (catInternal.value) categories.push('internal')
    if (catERC20.value) categories.push('erc20')
    if (catERC721.value) categories.push('erc721')
  }
  if (categories.length === 0) {
    errorMsg.value = '请至少选择一种资产类别'
    return
  }

  submitting.value = true
  errorMsg.value = ''
  try {
    await createBackfillJob({
      mode: activeMode.value,
      taskKey: taskKey.value.trim() || `backfill_${activeMode.value}`,
      addresses,
      categories,
      fromHeight: Number(fromHeight.value || 0),
      toHeight: Number(toHeight.value || 0),
    })
    showToast(`${providerTitle.value} 精准回填任务已创建，后台将自动限速翻页回填`)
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
    <div class="panel-head" style="margin-bottom: 4px">
      <strong>方案二说明 · {{ providerTitle }} 精准全历史回填（<code>{{ isTRON ? 'TronGrid REST v1' : isSolana ? 'Helius Enhanced Tx' : 'alchemy_getAssetTransfers' }}</code>）</strong>
      <StatusBadge :variant="providerReady ? 'ok' : 'err'" dot>
        {{ providerReady ? `${providerTitle} API 已就绪` : `未配置 ${providerTitle} 节点` }}
      </StatusBadge>
    </div>
    <div style="color: var(--muted)">
      <template v-if="isTRON">
        适用于拉取波场地址<strong>历史 TRC-20 与原生 TRX 转账</strong>，后台自动按 <strong>from / to 双向分页 + 限速</strong> 并补齐真实区块高度，<strong>绝不触碰主游标 indexer_cursor</strong>。
      </template>
      <template v-else-if="isSolana">
        适用于拉取 Solana 地址<strong>历史 SPL Token 与原生 SOL 转账</strong>，后台自动按 <strong>before 签名分页</strong> 回填，<strong>绝不触碰主游标 indexer_cursor</strong>。
        <span v-if="cfg && !providerReady">
          请先在 <code>.env</code> 配置 <code>HELIUS_DEVNET_API_KEY</code> 或 <code>HELIUS_MAINNET_API_KEY</code> 后重启服务。
        </span>
      </template>
      <template v-else>
        适用于拉取老地址<strong>从创世块（0）至今的全部历史交易</strong>（含外层原生 ETH、合约内部转账 Internal Tx、ERC-20 与 ERC-721），后台自动按 <strong>from / to 双向分页 + 限速（~1.5 req/s）</strong> 并补拉真实规范区块头，<strong>绝不触碰主游标 indexer_cursor</strong>。
        <span v-if="cfg && !providerReady">
          请先在 <code>.env</code> 配置 <code>{{ cfg.expectedEnvHint }}</code> 后重启 indexer。
        </span>
      </template>
    </div>
  </section>

  <form class="card" style="padding: 16px 18px; margin-bottom: 14px" @submit.prevent="handleSubmit">
    <div class="panel-head" style="margin-bottom: 10px">
      <h3 class="panel-title">创建 {{ providerTitle }} 全历史回填任务</h3>
      <button type="button" class="mini-btn" @click="importWatchedAddresses">从「监听地址」一键导入启用地址</button>
    </div>

    <div class="field" style="margin-bottom: 12px">
      <label for="alcAddrs">目标地址集合（每行一个，或用逗号 / 空格分隔）</label>
      <textarea
        id="alcAddrs"
        v-model="addressesText"
        rows="3"
        class="mono"
        placeholder="0x1111...&#10;0x2222..."
        style="width: 100%; padding: 8px 10px; border: 1px solid var(--border); border-radius: 6px; font-size: 12px; background: var(--bg); color: var(--text)"
      />
    </div>

    <div style="display: flex; flex-wrap: wrap; gap: 12px; align-items: flex-end; margin-bottom: 12px">
      <div class="field" style="min-width: 170px">
        <label for="alcFrom">起始区块（0 = 创世块）</label>
        <input id="alcFrom" v-model="fromHeight" type="number" min="0" />
      </div>
      <div class="field" style="min-width: 170px">
        <label for="alcTo">结束区块（0 = latest）</label>
        <input id="alcTo" v-model="toHeight" type="number" min="0" />
      </div>
      <div class="field" style="min-width: 170px">
        <label for="alcTaskKey">写入任务标识 (task_key)</label>
        <input id="alcTaskKey" v-model="taskKey" placeholder="backfill_alchemy" />
      </div>
    </div>

    <div
      style="margin-bottom: 12px; padding: 10px 12px; border-radius: 8px; background: rgba(16, 185, 129, 0.1); border: 1px solid rgba(52, 211, 153, 0.35); color: #a7f3d0; font-size: 12.5px; line-height: 1.55"
    >
      <strong>✓ 已开启自动去重：</strong>Alchemy 的 <code>external</code> 原生转账归一化为 <code>tx</code>，<code>erc20 / erc721</code> 自动提取真实 <code>logIndex</code>，与实时扫描<strong>自动按 <code>(tx_hash, event_index)</code> 去重</strong>；<code>internal</code> 等无日志序号记录按业务五元组兜底去重，<strong>同一笔交易不会重复存储</strong>。
    </div>

    <div style="display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 12px">
      <div v-if="isTRON" class="cell-inline" style="gap: 16px; font-size: 13px">
        <label class="toggle"><input v-model="catTRX" type="checkbox" /> trx（原生 TRX）</label>
        <label class="toggle"><input v-model="catTRC20" type="checkbox" /> trc20</label>
      </div>
      <div v-else-if="isSolana" class="cell-inline" style="gap: 16px; font-size: 13px">
        <label class="toggle"><input v-model="catSOL" type="checkbox" /> sol（原生 SOL）</label>
        <label class="toggle"><input v-model="catSPL" type="checkbox" /> spl</label>
      </div>
      <div v-else class="cell-inline" style="gap: 16px; font-size: 13px">
        <label class="toggle"><input v-model="catExternal" type="checkbox" /> external（原生 ETH）</label>
        <label class="toggle"><input v-model="catInternal" type="checkbox" /> internal（内部转账）</label>
        <label class="toggle"><input v-model="catERC20" type="checkbox" /> erc20</label>
        <label class="toggle"><input v-model="catERC721" type="checkbox" /> erc721</label>
      </div>
      <button type="submit" class="primary" :disabled="submitting || !providerReady">
        {{ submitting ? '创建中...' : `启动 ${providerTitle} 全历史回填` }}
      </button>
    </div>
  </form>

  <div v-if="errorMsg" class="error-box">操作失败：{{ errorMsg }}</div>

  <section class="card table-card">
    <div class="panel-head" style="padding: 14px 16px 0">
      <h3 class="panel-title">{{ providerTitle }} 回填任务列表（共 {{ jobs.length }} 条）</h3>
      <span style="font-size: 12px; color: var(--muted)">保存 pageKey 断点，支持进程重启续拉与幂等去重</span>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>状态</th>
            <th>地址数</th>
            <th>类别</th>
            <th>区块范围</th>
            <th>已翻页数</th>
            <th>已补条数</th>
            <th>错误信息</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && jobs.length === 0">
            <td colspan="9" class="empty">暂无 {{ providerTitle }} 回填任务</td>
          </tr>
          <tr v-for="j in jobs" :key="j.id">
            <td class="mono">{{ j.id }}</td>
            <td><StatusBadge :variant="statusVariant(j.status)">{{ j.status }}</StatusBadge></td>
            <td class="mono" :title="(j.addresses || []).join('\n')">{{ (j.addresses || []).length }}</td>
            <td class="mono">{{ (j.categories || []).join(', ') }}</td>
            <td class="mono">{{ j.fromHeight }} → {{ j.toHeight || 'latest' }}</td>
            <td class="mono">{{ j.scannedCount }} 页</td>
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

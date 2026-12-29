<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import BlockChart from '@/components/BlockChart.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TransferDetailDrawer from '@/components/TransferDetailDrawer.vue'
import { useIndexerData } from '@/composables/useIndexerData'
import type { TransferItem } from '@/types/indexer'
import { formatTokenAmount, shortHash } from '@/utils/format'

const router = useRouter()
const {
  chains,
  activeChain,
  activeNetwork,
  status,
  tasks,
  sampleTransfers,
  enabledTaskCount,
  totalReorgs,
  selectNetwork,
} = useIndexerData()
const selectedRow = ref<TransferItem | null>(null)

function goTransfersWithQuery(query: Record<string, string>) {
  selectedRow.value = null
  void router.push({ name: 'transfers', query })
}
</script>

<template>
  <section v-if="chains.length > 0" class="card" style="padding: 12px 16px; margin-bottom: 14px">
    <div class="cell-inline" style="flex-wrap: wrap; gap: 8px">
      <span style="font-size: 13px; color: var(--muted)">数据库已接入网络（点击切换）：</span>
      <button
        v-for="c in chains"
        :key="c.network"
        type="button"
        class="mini-btn"
        :style="
          c.network === activeNetwork
            ? 'border-color: var(--accent); background: var(--accent-bg); color: var(--text); font-weight: 600'
            : ''
        "
        @click="selectNetwork(c.network)"
      >
        {{ c.network }}
        <span style="margin-left: 4px; opacity: 0.75">
          ({{ c.active ? '采集中' : '历史只读' }})
        </span>
      </button>
    </div>
  </section>

  <section class="stats-grid">
    <div class="card">
      <div class="stat-label">当前链网络 / Network ID</div>
      <div class="stat-value">{{ status?.network || '—' }}</div>
      <div class="stat-sub">
        chainNetworkId: {{ status?.chainNetworkId ?? '—' }}
        <span v-if="activeChain && !activeChain.active"> · 仅查看数据库历史</span>
      </div>
    </div>
    <div class="card">
      <div class="stat-label">已同步高度</div>
      <div class="stat-value">{{ status?.synced ? status.lastBlock : '未同步' }}</div>
      <div class="stat-sub">{{ status?.lastHash ? shortHash(status.lastHash, 10, 8) : '—' }}</div>
    </div>
    <div class="card">
      <div class="stat-label">链头高度 / Lag</div>
      <div class="stat-value">{{ status?.chainHead ?? '—' }} / {{ status?.lag ?? '—' }}</div>
      <div class="stat-sub">
        {{ activeChain && !activeChain.active ? '当前未开启实时采集' : '实时链头延迟' }}
      </div>
    </div>
    <div class="card">
      <div class="stat-label">启用任务 / 累计 Reorg</div>
      <div class="stat-value">{{ enabledTaskCount }} / {{ totalReorgs }}</div>
      <div class="stat-sub">总声明任务数：{{ tasks.length }}</div>
    </div>
  </section>

  <BlockChart :transfers="sampleTransfers" />

  <section class="card table-card">
    <div class="panel-head" style="padding: 14px 16px 0">
      <h3 class="panel-title">最新转账快览</h3>
      <button class="mini-btn" @click="router.push({ name: 'transfers' })">查看全部 →</button>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>区块</th>
            <th>类型</th>
            <th>命中任务</th>
            <th>交易哈希</th>
            <th>转出 → 转入</th>
            <th>金额 / 数量</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="sampleTransfers.length === 0">
            <td colspan="6" class="empty">暂无转账记录</td>
          </tr>
          <tr
            v-for="row in sampleTransfers.slice(0, 8)"
            :key="row.id"
            class="clickable"
            @click="selectedRow = row"
          >
            <td class="mono">{{ row.blockHeight }}</td>
            <td>
              <StatusBadge :variant="row.transferType === 'NFT' ? 'nft' : row.transferType === 'NATIVE' ? 'ok' : 'token'">
                {{ row.transferType }}
              </StatusBadge>
            </td>
            <td class="mono">{{ row.taskKeys?.join('、') || row.taskKey }}</td>
            <td class="mono">{{ shortHash(row.txHash, 10, 6) }}</td>
            <td class="mono">{{ shortHash(row.fromAddress, 6, 4) }} → {{ shortHash(row.toAddress, 6, 4) }}</td>
            <td class="mono amount" :title="row.amountRaw">
              {{ row.tokenDecimals ? formatTokenAmount(row.amountRaw, row.tokenDecimals, row.tokenSymbol) : row.amountRaw }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>

  <TransferDetailDrawer
    :row="selectedRow"
    :network="status?.network"
    @close="selectedRow = null"
    @filter-address="(a) => goTransfersWithQuery({ address: a })"
    @filter-token="(t) => goTransfersWithQuery({ token: t })"
  />
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import BlockChart from '@/components/BlockChart.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TransferDetailDrawer from '@/components/TransferDetailDrawer.vue'
import { useIndexerData } from '@/composables/useIndexerData'
import type { TransferItem } from '@/types/indexer'
import { shortHash } from '@/utils/format'

const router = useRouter()
const { status, tasks, sampleTransfers, enabledTaskCount, totalReorgs } = useIndexerData()
const selectedRow = ref<TransferItem | null>(null)

function goTransfersWithQuery(query: Record<string, string>) {
  selectedRow.value = null
  void router.push({ name: 'transfers', query })
}
</script>

<template>
  <section class="stats-grid">
    <div class="card">
      <div class="stat-label">链网络 / Network ID</div>
      <div class="stat-value">{{ status?.network || '—' }}</div>
      <div class="stat-sub">chainNetworkId: {{ status?.chainNetworkId ?? '—' }}</div>
    </div>
    <div class="card">
      <div class="stat-label">已同步高度</div>
      <div class="stat-value">{{ status?.synced ? status.lastBlock : '未同步' }}</div>
      <div class="stat-sub">{{ status?.lastHash ? shortHash(status.lastHash, 10, 8) : '—' }}</div>
    </div>
    <div class="card">
      <div class="stat-label">链头高度 / Lag</div>
      <div class="stat-value">{{ status?.chainHead ?? '—' }} / {{ status?.lag ?? '—' }}</div>
      <div class="stat-sub">含确认数缓冲（默认 6 块）</div>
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
            <th>任务</th>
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
              <StatusBadge :variant="row.transferType === 'NFT' ? 'nft' : 'token'">
                {{ row.transferType }}
              </StatusBadge>
            </td>
            <td class="mono">{{ row.taskKey }}</td>
            <td class="mono">{{ shortHash(row.txHash, 10, 6) }}</td>
            <td class="mono">{{ shortHash(row.fromAddress, 6, 4) }} → {{ shortHash(row.toAddress, 6, 4) }}</td>
            <td class="mono amount">{{ row.amountRaw }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>

  <TransferDetailDrawer
    :row="selectedRow"
    @close="selectedRow = null"
    @filter-address="(a) => goTransfersWithQuery({ address: a })"
    @filter-token="(t) => goTransfersWithQuery({ token: t })"
  />
</template>

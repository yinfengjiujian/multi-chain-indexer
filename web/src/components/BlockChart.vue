<script setup lang="ts">
import { computed } from 'vue'
import type { TransferItem } from '@/types/indexer'

const props = defineProps<{
  transfers: TransferItem[]
}>()

// 按区块高度聚合 ERC-20 与 ERC-721 笔数，取最近 8 个区块展示堆叠柱状图。
// Aggregate ERC-20 and ERC-721 transfer counts per block for the latest 8 blocks.
const bars = computed(() => {
  const map = new Map<number, { block: number; erc20: number; erc721: number }>()
  for (const r of props.transfers) {
    let entry = map.get(r.blockHeight)
    if (!entry) {
      entry = { block: r.blockHeight, erc20: 0, erc721: 0 }
      map.set(r.blockHeight, entry)
    }
    if (r.transferType === 'NFT') entry.erc721++
    else entry.erc20++
  }
  const rows = Array.from(map.values()).sort((a, b) => a.block - b.block).slice(-8)
  const max = Math.max(1, ...rows.map((r) => r.erc20 + r.erc721))
  return rows.map((r) => ({
    ...r,
    total: r.erc20 + r.erc721,
    erc20Pct: Math.round((r.erc20 / max) * 100),
    erc721Pct: Math.round((r.erc721 / max) * 100),
  }))
})
</script>

<template>
  <section class="card" style="margin-bottom: 16px">
    <div class="panel-head">
      <h3 class="panel-title">近期区块转账分布（基于最新 50 条采样）</h3>
      <div class="legend">
        <span><i class="legend-dot" style="background: #38bdf8"></i>ERC-20 TOKEN</span>
        <span><i class="legend-dot" style="background: #a78bfa"></i>ERC-721 NFT</span>
      </div>
    </div>
    <div v-if="bars.length === 0" class="empty">暂无统计数据</div>
    <div v-else class="chart-bars">
      <div v-for="b in bars" :key="b.block" class="bar-group">
        <span class="bar-count">{{ b.total }}</span>
        <div class="bar-stack" :title="`TOKEN: ${b.erc20} / NFT: ${b.erc721}`">
          <div class="bar-seg erc20" :style="{ height: `${b.erc20Pct}%` }"></div>
          <div class="bar-seg erc721" :style="{ height: `${b.erc721Pct}%` }"></div>
        </div>
        <span class="bar-label">#{{ b.block }}</span>
      </div>
    </div>
  </section>
</template>

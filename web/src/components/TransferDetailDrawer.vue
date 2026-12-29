<script setup lang="ts">
import { useToast } from '@/composables/useToast'
import type { TransferItem } from '@/types/indexer'
import { blockExplorerUrl, explorerName, formatTokenAmount, txExplorerUrl } from '@/utils/format'
import StatusBadge from './StatusBadge.vue'

defineProps<{
  row: TransferItem | null
  network?: string
}>()

const emit = defineEmits<{
  close: []
  filterAddress: [addr: string]
  filterToken: [addr: string]
}>()

const { copyWithToast } = useToast()
</script>

<template>
  <div v-if="row" class="drawer-mask" @click.self="emit('close')">
    <div class="drawer">
      <div class="panel-head">
        <h3 class="panel-title">转账详情 #{{ row.id }}</h3>
        <button class="mini-btn" @click="emit('close')">关闭</button>
      </div>

      <div class="drawer-row">
        <span class="drawer-label">类型 / 首次来源 / 解码器</span>
        <span class="drawer-val">
          <StatusBadge :variant="row.transferType === 'NFT' ? 'nft' : row.transferType === 'NATIVE' ? 'ok' : 'token'">
            {{ row.transferType }}
          </StatusBadge>
          <span class="mono" style="margin-left: 8px">{{ row.taskKey }}</span>
          <span class="mono" style="margin-left: 8px; color: var(--muted)">
            {{ row.decoderName }}@{{ row.decoderVersion }}
          </span>
        </span>
      </div>

      <div class="drawer-row">
        <span class="drawer-label">命中任务</span>
        <span class="drawer-val mono">{{ row.taskKeys?.join('、') || row.taskKey }}</span>
      </div>

      <div class="drawer-row">
        <span class="drawer-label">区块高度 / 日志序号</span>
        <span class="drawer-val mono">
          <a class="ext-link" :href="blockExplorerUrl(row.blockHeight, network)" target="_blank" rel="noreferrer">
            {{ row.blockHeight }} ↗
          </a>
          · eventIndex={{ row.eventIndex }}
        </span>
      </div>

      <div class="drawer-row">
        <span class="drawer-label">交易哈希 (txHash)</span>
        <span class="drawer-val mono">{{ row.txHash }}</span>
        <span class="cell-inline" style="margin-top: 4px">
          <button class="mini-btn" @click="copyWithToast(row.txHash, '交易哈希')">复制哈希</button>
          <a class="ext-link" style="font-size: 12px" :href="txExplorerUrl(row.txHash, network)" target="_blank" rel="noreferrer">
            在 {{ explorerName(network) }} 打开 ↗
          </a>
        </span>
      </div>

      <div class="drawer-row">
        <span class="drawer-label">代币 / NFT 合约地址</span>
        <span class="drawer-val mono">{{ row.tokenAddress }}</span>
        <span class="cell-inline" style="margin-top: 4px">
          <button class="mini-btn" @click="copyWithToast(row.tokenAddress, '合约地址')">复制地址</button>
          <button class="mini-btn" @click="emit('filterToken', row.tokenAddress)">按该合约筛选</button>
        </span>
      </div>

      <div class="drawer-row">
        <span class="drawer-label">发送方 (from)</span>
        <span class="drawer-val mono">{{ row.fromAddress }}</span>
        <span class="cell-inline" style="margin-top: 4px">
          <button class="mini-btn" @click="copyWithToast(row.fromAddress, '发送方地址')">复制地址</button>
          <button class="mini-btn" @click="emit('filterAddress', row.fromAddress)">反查全部记录</button>
        </span>
      </div>

      <div class="drawer-row">
        <span class="drawer-label">接收方 (to)</span>
        <span class="drawer-val mono">{{ row.toAddress }}</span>
        <span class="cell-inline" style="margin-top: 4px">
          <button class="mini-btn" @click="copyWithToast(row.toAddress, '接收方地址')">复制地址</button>
          <button class="mini-btn" @click="emit('filterAddress', row.toAddress)">反查全部记录</button>
        </span>
      </div>

      <div class="drawer-row" style="border-bottom: none">
        <span class="drawer-label">精确金额 / 数量 (amountRaw, uint256)</span>
        <span v-if="row.tokenDecimals" class="drawer-val" style="font-size: 16px; font-weight: 600">
          {{ formatTokenAmount(row.amountRaw, row.tokenDecimals, row.tokenSymbol) }}
        </span>
        <span class="drawer-val mono" style="font-size: 14px">{{ row.amountRaw }}</span>
        <button class="mini-btn" style="align-self: flex-start; margin-top: 4px" @click="copyWithToast(row.amountRaw, '金额')">
          复制金额
        </button>
      </div>
    </div>
  </div>
</template>

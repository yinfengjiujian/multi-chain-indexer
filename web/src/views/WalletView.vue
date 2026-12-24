<script setup lang="ts">
import { ref } from 'vue'
import type { Address } from 'viem'
import StatusBadge from '@/components/StatusBadge.vue'
import { connectSepoliaWallet, hasInjectedWallet, sendSepoliaTestTx } from '@/services/wallet'
import { shortHash, txExplorerUrl } from '@/utils/format'

const walletAvailable = hasInjectedWallet()
const walletAddr = ref<Address | ''>('')
const txTo = ref('')
const txAmount = ref('0.0001')
const txBusy = ref(false)
const txHash = ref('')
const txError = ref('')

async function handleConnect() {
  txError.value = ''
  txBusy.value = true
  try {
    const acct = await connectSepoliaWallet()
    walletAddr.value = acct
    if (!txTo.value) txTo.value = acct
  } catch (err) {
    txError.value = err instanceof Error ? err.message : String(err)
  } finally {
    txBusy.value = false
  }
}

async function handleSend() {
  if (!walletAddr.value || !txTo.value.trim()) return
  txError.value = ''
  txHash.value = ''
  txBusy.value = true
  try {
    txHash.value = await sendSepoliaTestTx(
      walletAddr.value,
      txTo.value.trim() as Address,
      txAmount.value.trim(),
    )
  } catch (err) {
    txError.value = err instanceof Error ? err.message : String(err)
  } finally {
    txBusy.value = false
  }
}
</script>

<template>
  <section class="card" style="max-width: 680px">
    <div class="panel-head">
      <h3 class="panel-title">Sepolia 测试转账演示（viem + MetaMask）</h3>
      <button v-if="!walletAddr" :disabled="txBusy || !walletAvailable" @click="handleConnect">
        连接 MetaMask
      </button>
      <StatusBadge v-else variant="ok">
        <span class="mono">{{ shortHash(walletAddr, 6, 4) }}</span>
      </StatusBadge>
    </div>
    <p class="panel-hint" style="margin: 0 0 12px">
      通过浏览器钱包连接 Ethereum Sepolia 测试网并发送一笔小额 ETH 转账，广播后可直接跳转 Etherscan 查看链上确认情况。
    </p>
    <div v-if="!walletAvailable" class="error-box">
      当前浏览器未检测到 MetaMask 或其他 EIP-1193 钱包扩展。
    </div>
    <template v-else>
      <div class="wallet-form">
        <div class="field">
          <label for="txTo">接收地址</label>
          <input id="txTo" v-model="txTo" placeholder="0x...（默认自己）" />
        </div>
        <div class="field">
          <label for="txAmount">金额 (ETH)</label>
          <input id="txAmount" v-model="txAmount" />
        </div>
        <button class="primary" :disabled="!walletAddr || txBusy" @click="handleSend">
          {{ txBusy ? '处理中...' : '发送测试' }}
        </button>
      </div>
      <div v-if="txHash" class="wallet-info">
        已广播交易：
        <a class="ext-link mono" :href="txExplorerUrl(txHash)" target="_blank" rel="noreferrer">
          {{ txHash }} ↗
        </a>
      </div>
      <div v-if="txError" class="wallet-info" style="color: var(--err)">{{ txError }}</div>
    </template>
  </section>
</template>

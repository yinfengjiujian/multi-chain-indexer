<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import { useAuth } from '@/composables/useAuth'
import { useIndexerData } from '@/composables/useIndexerData'
import { useToast } from '@/composables/useToast'
import {
  createWatchedAddress,
  deleteWatchedAddress,
  fetchWatchedAddresses,
  updateWatchedAddress,
} from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { WatchedAddress } from '@/types/indexer'
import { shortHash } from '@/utils/format'

const router = useRouter()
const { signOut } = useAuth()
const { refreshTick } = useIndexerData()
const { showToast, copyWithToast } = useToast()

const items = ref<WatchedAddress[]>([])
const loading = ref(false)
const saving = ref(false)
const errorMsg = ref('')

const newAddress = ref('')
const newLabel = ref('')
const newEnabled = ref(true)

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
    const res = await fetchWatchedAddresses()
    items.value = res.items ?? []
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    loading.value = false
  }
}

async function handleCreate() {
  const addr = newAddress.value.trim()
  if (!addr) {
    errorMsg.value = '请输入监听地址'
    return
  }
  saving.value = true
  errorMsg.value = ''
  try {
    await createWatchedAddress({
      address: addr,
      label: newLabel.value.trim(),
      enabled: newEnabled.value,
    })
    newAddress.value = ''
    newLabel.value = ''
    newEnabled.value = true
    showToast('监听地址已保存（后台 10s 内自动热加载）')
    await loadList()
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    saving.value = false
  }
}

async function toggleEnabled(row: WatchedAddress) {
  errorMsg.value = ''
  try {
    await updateWatchedAddress(row.id, { enabled: !row.enabled })
    showToast(row.enabled ? '已停用监听地址' : '已启用监听地址')
    await loadList()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

async function editLabel(row: WatchedAddress) {
  const next = window.prompt('请输入新的备注标签：', row.label)
  if (next === null) return
  errorMsg.value = ''
  try {
    await updateWatchedAddress(row.id, { label: next.trim() })
    showToast('备注已更新')
    await loadList()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

async function handleDelete(row: WatchedAddress) {
  if (!window.confirm(`确认删除监听地址 ${row.address}？`)) return
  errorMsg.value = ''
  try {
    await deleteWatchedAddress(row.id)
    showToast('监听地址已删除')
    await loadList()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

function viewTransfers(addr: string) {
  void router.push({ path: '/transfers', query: { address: addr } })
}

watch(refreshTick, () => {
  void loadList()
})

onMounted(() => {
  void loadList()
})
</script>

<template>
  <form class="card filters" @submit.prevent="handleCreate">
    <div class="field" style="flex: 2; min-width: 240px">
      <label for="watchAddr">新增 / 更新监听地址（EVM 自动小写，Base58 保留大小写）</label>
      <input id="watchAddr" v-model="newAddress" placeholder="0x... 或 Base58 地址" />
    </div>
    <div class="field" style="flex: 1; min-width: 160px">
      <label for="watchLabel">备注标签</label>
      <input id="watchLabel" v-model="newLabel" placeholder="例如：商户充币 / VIP 钱包" />
    </div>
    <div class="field" style="min-width: 110px">
      <label for="watchEnabled">初始状态</label>
      <select id="watchEnabled" v-model="newEnabled">
        <option :value="true">启用</option>
        <option :value="false">停用</option>
      </select>
    </div>
    <button type="submit" class="primary" :disabled="saving">{{ saving ? '保存中...' : '保存地址' }}</button>
  </form>

  <div v-if="errorMsg" class="error-box">操作失败：{{ errorMsg }}</div>

  <section class="card table-card">
    <div class="panel-head" style="padding: 14px 16px 0">
      <h3 class="panel-title">监听地址列表（共 {{ items.length }} 条）</h3>
      <span style="font-size: 12px; color: var(--muted)">变更由 AddressReloader 按主键游标热加载到内存 Scope</span>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>地址</th>
            <th>备注标签</th>
            <th>状态</th>
            <th>更新时间</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && items.length === 0">
            <td colspan="6" class="empty">暂无监听地址，可在上方表单新增</td>
          </tr>
          <tr v-for="row in items" :key="row.id">
            <td class="mono">{{ row.id }}</td>
            <td class="mono">
              <span class="cell-inline">
                <span :title="row.address">{{ shortHash(row.address, 10, 8) }}</span>
                <button type="button" class="mini-btn" @click="copyWithToast(row.address, '监听地址')">复制</button>
              </span>
            </td>
            <td>{{ row.label || '-' }}</td>
            <td>
              <StatusBadge :variant="row.enabled ? 'ok' : 'muted'" dot>
                {{ row.enabled ? '启用中' : '已停用' }}
              </StatusBadge>
            </td>
            <td class="mono" style="font-size: 12px">{{ row.updatedAt?.replace('T', ' ').slice(0, 19) }}</td>
            <td>
              <span class="cell-inline">
                <button type="button" class="mini-btn" @click="viewTransfers(row.address)">查看流水</button>
                <button type="button" class="mini-btn" @click="editLabel(row)">改备注</button>
                <button type="button" class="mini-btn" @click="toggleEnabled(row)">
                  {{ row.enabled ? '停用' : '启用' }}
                </button>
                <button type="button" class="mini-btn" style="color: #b91c1c" @click="handleDelete(row)">删除</button>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

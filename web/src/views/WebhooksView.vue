<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import { useAuth } from '@/composables/useAuth'
import { useIndexerData } from '@/composables/useIndexerData'
import { useToast } from '@/composables/useToast'
import {
  createWebhook,
  deleteWebhook,
  fetchWebhookDeliveries,
  fetchWebhooks,
  retryWebhookDelivery,
  updateWebhook,
} from '@/services/api'
import { UnauthorizedError } from '@/services/http'
import type { WebhookDelivery, WebhookEndpoint } from '@/types/indexer'
import { shortHash } from '@/utils/format'

const router = useRouter()
const { signOut } = useAuth()
const { refreshTick } = useIndexerData()
const { showToast, copyWithToast } = useToast()

const endpoints = ref<WebhookEndpoint[]>([])
const deliveries = ref<WebhookDelivery[]>([])
const deliveryStatus = ref('')
const loading = ref(false)
const saving = ref(false)
const errorMsg = ref('')

const formName = ref('')
const formURL = ref('')
const formSecretEnv = ref('')
const formEvents = ref('transfer')

async function handleAuthOrError(err: unknown) {
  if (err instanceof UnauthorizedError) {
    signOut()
    await router.push({ name: 'login' })
    return
  }
  errorMsg.value = err instanceof Error ? err.message : String(err)
}

async function loadAll() {
  loading.value = true
  errorMsg.value = ''
  try {
    const [epRes, delRes] = await Promise.all([
      fetchWebhooks(),
      fetchWebhookDeliveries(deliveryStatus.value, 50),
    ])
    endpoints.value = epRes.items ?? []
    deliveries.value = delRes.items ?? []
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    loading.value = false
  }
}

async function handleCreate() {
  if (!formName.value.trim() || !formURL.value.trim()) {
    errorMsg.value = '请填写端点名称与回调 URL'
    return
  }
  saving.value = true
  errorMsg.value = ''
  try {
    const events = formEvents.value
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
    await createWebhook({
      name: formName.value.trim(),
      url: formURL.value.trim(),
      secretEnvKey: formSecretEnv.value.trim(),
      events,
      enabled: true,
    })
    formName.value = ''
    formURL.value = ''
    formSecretEnv.value = ''
    showToast('Webhook 端点已保存')
    await loadAll()
  } catch (err) {
    await handleAuthOrError(err)
  } finally {
    saving.value = false
  }
}

async function toggleEndpoint(row: WebhookEndpoint) {
  errorMsg.value = ''
  try {
    await updateWebhook(row.id, { enabled: !row.enabled })
    showToast(row.enabled ? '已停用端点' : '已启用端点')
    await loadAll()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

async function removeEndpoint(row: WebhookEndpoint) {
  if (!window.confirm(`确认删除端点 "${row.name}"？其关联投递记录也会一并删除。`)) return
  errorMsg.value = ''
  try {
    await deleteWebhook(row.id)
    showToast('Webhook 端点已删除')
    await loadAll()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

async function handleRetry(row: WebhookDelivery) {
  errorMsg.value = ''
  try {
    await retryWebhookDelivery(row.id)
    showToast(`投递 #${row.id} 已重置为 pending，等待后台重试`)
    await loadAll()
  } catch (err) {
    await handleAuthOrError(err)
  }
}

function deliveryVariant(status: string): 'ok' | 'err' | 'muted' | 'token' | 'nft' {
  if (status === 'delivered') return 'ok'
  if (status === 'failed') return 'err'
  if (status === 'retrying') return 'token'
  return 'muted'
}

watch(refreshTick, () => {
  void loadAll()
})

onMounted(() => {
  void loadAll()
})
</script>

<template>
  <form class="card filters" @submit.prevent="handleCreate">
    <div class="field" style="min-width: 140px">
      <label for="whName">端点名称</label>
      <input id="whName" v-model="formName" placeholder="例如：payment-hook" />
    </div>
    <div class="field" style="flex: 2; min-width: 240px">
      <label for="whUrl">回调 URL（仅 http / https）</label>
      <input id="whUrl" v-model="formURL" placeholder="https://your-service.example.com/webhook" />
    </div>
    <div class="field" style="min-width: 160px">
      <label for="whSecretEnv">密钥环境变量名（不存明文）</label>
      <input id="whSecretEnv" v-model="formSecretEnv" placeholder="例如：PAYMENT_WH_SECRET" />
    </div>
    <div class="field" style="min-width: 130px">
      <label for="whEvents">订阅事件</label>
      <input id="whEvents" v-model="formEvents" placeholder="transfer,reorg" />
    </div>
    <button type="submit" class="primary" :disabled="saving">{{ saving ? '保存中...' : '保存端点' }}</button>
  </form>

  <div v-if="errorMsg" class="error-box">操作失败：{{ errorMsg }}</div>

  <section class="card table-card" style="margin-bottom: 16px">
    <div class="panel-head" style="padding: 14px 16px 0">
      <h3 class="panel-title">回调端点列表（共 {{ endpoints.length }} 个）</h3>
      <span style="font-size: 12px; color: var(--muted)">投递时通过环境变量读取 HMAC-SHA256 密钥并附带 X-Indexer-Signature</span>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>名称</th>
            <th>回调 URL</th>
            <th>密钥引用名</th>
            <th>订阅事件</th>
            <th>状态</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && endpoints.length === 0">
            <td colspan="7" class="empty">暂无 Webhook 端点</td>
          </tr>
          <tr v-for="ep in endpoints" :key="ep.id">
            <td class="mono">{{ ep.id }}</td>
            <td class="mono">{{ ep.name }}</td>
            <td class="mono" :title="ep.url">{{ shortHash(ep.url, 24, 16) }}</td>
            <td class="mono">
              <span v-if="ep.secretEnvKey" class="cell-inline">
                <span>{{ ep.secretEnvKey }}</span>
                <button type="button" class="mini-btn" @click="copyWithToast(ep.secretEnvKey, '环境变量名')">复制</button>
              </span>
              <span v-else style="color: var(--muted)">未配置签名</span>
            </td>
            <td class="mono">{{ (ep.events || []).join(', ') || '-' }}</td>
            <td>
              <StatusBadge :variant="ep.enabled ? 'ok' : 'muted'" dot>
                {{ ep.enabled ? '启用中' : '已停用' }}
              </StatusBadge>
            </td>
            <td>
              <span class="cell-inline">
                <button type="button" class="mini-btn" @click="toggleEndpoint(ep)">
                  {{ ep.enabled ? '停用' : '启用' }}
                </button>
                <button type="button" class="mini-btn" style="color: #b91c1c" @click="removeEndpoint(ep)">删除</button>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>

  <section class="card table-card">
    <div class="panel-head" style="padding: 14px 16px 0">
      <h3 class="panel-title">投递审计与重试队列（最近 {{ deliveries.length }} 条）</h3>
      <div class="cell-inline">
        <select v-model="deliveryStatus" @change="loadAll">
          <option value="">全部状态</option>
          <option value="pending">pending</option>
          <option value="retrying">retrying</option>
          <option value="delivered">delivered</option>
          <option value="failed">failed</option>
          <option value="revoked">revoked（链重组作废）</option>
        </select>
      </div>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>ID</th>
            <th>端点</th>
            <th>事件 ID</th>
            <th>状态</th>
            <th>次数 / HTTP</th>
            <th>最近错误</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!loading && deliveries.length === 0">
            <td colspan="7" class="empty">暂无投递记录</td>
          </tr>
          <tr v-for="d in deliveries" :key="d.id">
            <td class="mono">{{ d.id }}</td>
            <td class="mono">{{ d.endpointName }}</td>
            <td class="mono">{{ shortHash(d.eventId, 10, 6) }}</td>
            <td>
              <StatusBadge :variant="deliveryVariant(d.status)">{{ d.status }}</StatusBadge>
            </td>
            <td class="mono">{{ d.attemptCount }} / {{ d.lastHttpStatus || '-' }}</td>
            <td style="max-width: 240px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap" :title="d.lastError">
              {{ d.lastError || '-' }}
            </td>
            <td>
              <button
                v-if="d.status !== 'delivered' && d.status !== 'revoked'"
                type="button"
                class="mini-btn"
                @click="handleRetry(d)"
              >
                立即重试
              </button>
              <span v-else style="color: var(--muted); font-size: 12px">{{ d.status === 'revoked' ? '已作废' : '已完成' }}</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

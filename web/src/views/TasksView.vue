<script setup lang="ts">
import { useRouter } from 'vue-router'
import StatusBadge from '@/components/StatusBadge.vue'
import { useIndexerData } from '@/composables/useIndexerData'
import { shortHash } from '@/utils/format'

const router = useRouter()
const { tasks } = useIndexerData()

function viewTaskTransfers(key: string) {
  void router.push({ name: 'transfers', query: { task_key: key } })
}
</script>

<template>
  <section class="card table-card">
    <div class="panel-head" style="padding: 16px 16px 0">
      <h3 class="panel-title">任务声明与独立游标（indexer_task + indexer_cursor）</h3>
      <span class="panel-hint">点击操作列跳转到对应任务流水</span>
    </div>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>任务标识</th>
            <th>解码器</th>
            <th>过滤 Scope</th>
            <th>状态</th>
            <th>最新游标高度</th>
            <th>最新区块哈希</th>
            <th>累计 Reorg</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="tasks.length === 0">
            <td colspan="8" class="empty">暂无任务记录</td>
          </tr>
          <tr v-for="t in tasks" :key="t.taskKey">
            <td class="mono">{{ t.taskKey }}</td>
            <td class="mono">{{ t.decoderName }}@{{ t.decoderVersion }}</td>
            <td class="mono">{{ t.scopeName }}</td>
            <td>
              <StatusBadge :variant="t.enabled ? 'ok' : 'muted'">
                {{ t.enabled ? '运行中' : '已禁用' }}
              </StatusBadge>
            </td>
            <td class="mono">{{ t.lastScannedHeight || '—' }}</td>
            <td class="mono">{{ t.lastBlockHash ? shortHash(t.lastBlockHash, 10, 8) : '—' }}</td>
            <td class="mono">{{ t.reorgEvents }}</td>
            <td>
              <button class="mini-btn" :disabled="!t.enabled" @click="viewTaskTransfers(t.taskKey)">
                查看流水
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

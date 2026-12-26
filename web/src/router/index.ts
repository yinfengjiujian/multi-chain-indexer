import { createRouter, createWebHistory } from 'vue-router'
import { ensureAuthInitialized, useAuth } from '@/composables/useAuth'
import AdminLayout from '@/layouts/AdminLayout.vue'
import BackfillAlchemyView from '@/views/BackfillAlchemyView.vue'
import BackfillRPCView from '@/views/BackfillRPCView.vue'
import FailedEventsView from '@/views/FailedEventsView.vue'
import LoginView from '@/views/LoginView.vue'
import OverviewView from '@/views/OverviewView.vue'
import SyncGapsView from '@/views/SyncGapsView.vue'
import TasksView from '@/views/TasksView.vue'
import TransfersView from '@/views/TransfersView.vue'
import WalletView from '@/views/WalletView.vue'
import WatchedAddressesView from '@/views/WatchedAddressesView.vue'
import WebhooksView from '@/views/WebhooksView.vue'

// 路由表：/login 独立渲染，其余视图挂载在 AdminLayout（左侧菜单 + 顶部栏）内。
// Routes: standalone /login plus nested admin views rendered inside AdminLayout.
const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: LoginView,
      meta: { title: '登录' },
    },
    {
      path: '/',
      component: AdminLayout,
      redirect: '/overview',
      meta: { requiresAuth: true },
      children: [
        {
          path: 'overview',
          name: 'overview',
          component: OverviewView,
          meta: { title: '系统概览' },
        },
        {
          path: 'transfers',
          name: 'transfers',
          component: TransfersView,
          meta: { title: '转账流水' },
        },
        {
          path: 'tasks',
          name: 'tasks',
          component: TasksView,
          meta: { title: '任务与游标' },
        },
        {
          path: 'watched-addresses',
          name: 'watched-addresses',
          component: WatchedAddressesView,
          meta: { title: '监听地址' },
        },
        {
          path: 'backfill/rpc',
          name: 'backfill-rpc',
          component: BackfillRPCView,
          meta: { title: '补历史 · RPC 区间' },
        },
        {
          path: 'backfill/alchemy',
          name: 'backfill-alchemy',
          component: BackfillAlchemyView,
          meta: { title: '补历史 · Alchemy 全历史' },
        },
        {
          path: 'webhooks',
          name: 'webhooks',
          component: WebhooksView,
          meta: { title: 'Webhook 管理' },
        },
        {
          path: 'dlq',
          name: 'dlq',
          component: FailedEventsView,
          meta: { title: '死信队列' },
        },
        {
          path: 'sync-gaps',
          name: 'sync-gaps',
          component: SyncGapsView,
          meta: { title: '同步缺口' },
        },
        {
          path: 'wallet',
          name: 'wallet',
          component: WalletView,
          meta: { title: '钱包演示' },
        },
      ],
    },
    {
      path: '/:pathMatch(.*)*',
      redirect: '/overview',
    },
  ],
})

// 全局登录守卫：未登录访问受保护路由自动跳转 /login，已登录访问 /login 自动进入概览页。
// Global auth guard redirecting unauthenticated users to /login and signed-in users to /overview.
router.beforeEach(async (to) => {
  await ensureAuthInitialized()
  const { isAuthenticated } = useAuth()

  if (to.meta.requiresAuth && !isAuthenticated.value) {
    return { name: 'login', query: { redirect: to.fullPath } }
  }
  if (to.name === 'login' && isAuthenticated.value) {
    return { name: 'overview' }
  }
  return true
})

export default router

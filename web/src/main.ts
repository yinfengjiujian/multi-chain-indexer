import { createApp } from 'vue'
import './style.css'
import App from './App.vue'
import router from './router'

// 挂载 Vue 3 根应用并注册 vue-router。
// Mount the root Vue 3 application with vue-router enabled.
createApp(App).use(router).mount('#app')

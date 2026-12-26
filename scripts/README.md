# 启动脚本说明 / Startup Scripts

## 测试环境（本地一键启动前后端）

```bash
./scripts/start-test.sh
```

- 自动加载 `.env`（**不会**打印密钥），默认使用 `configs/test.yaml` 与 `--mode=all`（含实时采集、回填 Worker、API 与管理后台）。
- 若本地 `postgres` 容器未启动，会自动执行 `docker compose up -d postgres`。
- 同时启动：
  - 后端：`http://127.0.0.1:18080`
  - 前端：`http://localhost:5173`（默认账号 `admin / admin123`）
- 按 **`Ctrl+C`** 会优雅同时停止前后端并释放 PostgreSQL 建议锁。
- 可选参数：`./scripts/start-test.sh --mode=api` 或 `--mode=indexer`。

## 生产环境（强校验 + 构建前后端）

1. 先准备独立的 **`.env.production`**（已忽略，严禁提交到 Git，也绝不复用测试 `.env`）：

```env
APP_ENV=production
PROD_DATABASE_DSN=postgres://...
ETH_MAINNET_RPC_URL=https://...
ADMIN_USER=你的管理员账号
ADMIN_PASS=你的强密码
ADMIN_TOKEN_SECRET=你的随机长密钥
# 可选：主网全历史回填
ALCHEMY_MAINNET_RPC_URL=https://eth-mainnet.g.alchemy.com/v2/你的主网KEY
```

2. 运行脚本：

```bash
# 构建 Go 二进制 + web/dist 静态前端，并以 exec 启动后端（推荐，web/dist 交给 Nginx/Caddy 托管）
./scripts/start-prod.sh

# 如需同时起一个本地静态预览服务（4173 端口）做内网验收：
./scripts/start-prod.sh --preview

# 跳过重复编译直接重启：
./scripts/start-prod.sh --skip-build
```

> 生产脚本内置 **Fail-Fast 校验**：若缺少任一必填环境变量，或 `APP_ENV != production`，会直接报错退出，绝不静默回退到测试库或默认密码。

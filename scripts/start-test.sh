#!/usr/bin/env bash
# 测试环境一键启动脚本（同时启动 Go 后端 + Vue 3 前端，Ctrl+C 统一优雅退出）。
# Test environment startup script (launches Go backend + Vue 3 frontend together; Ctrl+C stops both cleanly).

set -euo pipefail

# 定位仓库根目录，确保从任意目录执行脚本都能正常工作。
# Resolve repository root so the script works from any working directory.
ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

# 默认运行模式（可通过 --mode=all|indexer|api 覆盖）。
# Default runtime mode (override with --mode=all|indexer|api).
MODE="all"
for arg in "$@"; do
  case "$arg" in
    --mode=*) MODE="${arg#--mode=}" ;;
    *)
      echo "[ERROR] 未知参数: $arg （支持 --mode=all|indexer|api）" >&2
      echo "[ERROR] Unknown argument: $arg (supported: --mode=all|indexer|api)" >&2
      exit 1
      ;;
  esac
done

# 加载本地 .env（不打印任何密钥内容）。
# Load local .env without echoing any secret values.
if [[ -f "$ROOT_DIR/.env" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "$ROOT_DIR/.env"
  set +a
  echo "[INFO] 已加载 .env"
fi

# 测试环境安全默认值（仅在未配置时兜底，绝不硬编码商业 API Key）。
# Safe non-secret defaults for local test environment only.
export APP_ENV="test"
export SEPOLIA_RPC_URL="${SEPOLIA_RPC_URL:-https://ethereum-sepolia-rpc.publicnode.com}"
export TEST_DATABASE_DSN="${TEST_DATABASE_DSN:-postgres://${POSTGRES_USER:-indexer}:${POSTGRES_PASSWORD:-indexer}@127.0.0.1:${POSTGRES_PORT:-15432}/${POSTGRES_DB:-multi_chain_indexer}?sslmode=disable}"
export ADMIN_USER="${ADMIN_USER:-admin}"
export ADMIN_PASS="${ADMIN_PASS:-admin123}"

# 仅输出关键密钥「已配置 / 未配置」状态，绝不打印明文值。
# Log configured/unset status only — never print secret URLs or credentials.
alc_sep_state="未配置"
[[ -n "${ALCHEMY_SEPOLIA_RPC_URL:-}" ]] && alc_sep_state="已配置"
echo "[INFO] 环境=test | 模式=${MODE} | 后端=:18080 | 前端=http://localhost:5173"
echo "[INFO] Alchemy Sepolia=${alc_sep_state} | 管理账号=${ADMIN_USER}"

# 若本地 docker-compose postgres 服务未运行，则仅启动 postgres（不碰 indexer 容器）。
# Ensure local PostgreSQL container is running if Docker Compose is available.
if command -v docker >/dev/null 2>&1; then
  if ! docker compose ps --status running --services 2>/dev/null | grep -qx "postgres"; then
    echo "[INFO] 正在启动本地 PostgreSQL 容器..."
    docker compose up -d postgres
  fi
fi

# 检查前端依赖是否已安装。
# Install frontend dependencies only if node_modules is missing.
if [[ ! -d "$ROOT_DIR/web/node_modules" ]]; then
  echo "[INFO] 首次启动，正在安装前端依赖 (npm install)..."
  (cd "$ROOT_DIR/web" && npm install)
fi

BACKEND_PID=""
FRONTEND_PID=""

# 捕获退出信号，先发 SIGTERM 让 Go 优雅释放建议锁与连接池，再关闭前端。
# Trap exit signals to gracefully stop both backend and frontend processes.
cleanup() {
  echo ""
  echo "[INFO] 正在优雅停止测试环境服务..."
  if [[ -n "$FRONTEND_PID" ]] && kill -0 "$FRONTEND_PID" 2>/dev/null; then
    kill "$FRONTEND_PID" 2>/dev/null || true
  fi
  if [[ -n "$BACKEND_PID" ]] && kill -0 "$BACKEND_PID" 2>/dev/null; then
    kill -TERM "$BACKEND_PID" 2>/dev/null || true
    wait "$BACKEND_PID" 2>/dev/null || true
  fi
  if [[ -n "$FRONTEND_PID" ]]; then
    wait "$FRONTEND_PID" 2>/dev/null || true
  fi
  echo "[INFO] 测试环境前后端已全部停止。"
}
trap cleanup INT TERM EXIT

# 启动 Go 后端（--mode=all 同时开启索引、回填 Worker 与 API）。
# Start Go backend service.
echo "[INFO] 启动后端: go run ./cmd/indexer --mode=${MODE} --config configs/test.yaml"
go run ./cmd/indexer --mode="$MODE" --config configs/test.yaml &
BACKEND_PID=$!

# 启动 Vue 3 前端开发服务器（自动代理 /api /healthz /metrics 到 127.0.0.1:18080）。
# Start Vue 3 Vite dev server (proxies /api, /healthz, /metrics to 127.0.0.1:18080).
if [[ "$MODE" != "indexer" ]]; then
  echo "[INFO] 启动前端: (cd web && npm run dev)"
  (cd "$ROOT_DIR/web" && npm run dev) &
  FRONTEND_PID=$!
fi

echo "[INFO] 按 Ctrl+C 可同时停止前后端。"
# 任一子进程提前退出即触发 cleanup 收尾。
# Wait for child processes; exiting either triggers cleanup.
if [[ -n "$FRONTEND_PID" ]]; then
  wait "$BACKEND_PID" "$FRONTEND_PID"
else
  wait "$BACKEND_PID"
fi

#!/usr/bin/env bash
# 生产环境构建与启动脚本（Fail-Fast 强校验 + 编译二进制 + 构建前端静态包 web/dist）。
# Production build & startup script (fail-fast checks, Go binary build, Vue dist build).

set -euo pipefail

# 定位仓库根目录。
# Resolve repository root directory.
ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

# 默认模式 all；支持 --mode=all|indexer|api、--preview（启动前端静态预览）、--skip-build（跳过重复编译）。
# Default mode is all; supports --mode=all|indexer|api, --preview, and --skip-build.
MODE="all"
PREVIEW_WEB=false
SKIP_BUILD=false
for arg in "$@"; do
  case "$arg" in
    --mode=*) MODE="${arg#--mode=}" ;;
    --preview) PREVIEW_WEB=true ;;
    --skip-build) SKIP_BUILD=true ;;
    *)
      echo "[ERROR] 未知参数: $arg （支持 --mode=all|indexer|api --preview --skip-build）" >&2
      echo "[ERROR] Unknown argument: $arg (supported: --mode=all|indexer|api --preview --skip-build)" >&2
      exit 1
      ;;
  esac
done

# 仅加载独立的 .env.production，严禁静默回退读取测试环境 .env（环境隔离红线）。
# Load .env.production only — never fall back to test .env.
if [[ -f "$ROOT_DIR/.env.production" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "$ROOT_DIR/.env.production"
  set +a
  echo "[INFO] 已加载 .env.production"
fi

# 强制生产环境标识校验，防止误把 APP_ENV=test 带进生产脚本。
# Enforce APP_ENV=production strictly.
if [[ -n "${APP_ENV:-}" && "${APP_ENV}" != "production" ]]; then
  echo "[ERROR] APP_ENV=${APP_ENV} 与生产脚本冲突，拒绝启动！" >&2
  exit 1
fi
export APP_ENV="production"

# Fail-Fast 强校验：生产环境全部公共安全变量必须显式注入，禁止任何测试默认值兜底。
# 各链的 RPC URL 由 Go 配置校验器按 configs/production.yaml 中实际 enabled: true 的链逐项强校验。
# Fail-fast validation requiring core production secrets explicitly; per-chain RPC URLs are validated by Go for enabled chains.
missing=()
for var in PROD_DATABASE_DSN ADMIN_USER ADMIN_PASS ADMIN_TOKEN_SECRET; do
  if [[ -z "${!var:-}" ]]; then
    missing+=("$var")
  fi
done
if (( ${#missing[@]} > 0 )); then
  echo "[ERROR] 生产环境缺少必填环境变量: ${missing[*]}" >&2
  echo "[ERROR] 请在 .env.production 或部署平台 Secret 中配置后重试（绝不使用测试库或默认密码）。" >&2
  exit 1
fi

# 打印脱敏状态摘要（绝不回显密钥值）。
# Print non-secret readiness summary.
eth_main_state="未配置"
alc_main_state="未配置"
tron_main_state="未配置"
tron_key_state="未配置"
[[ -n "${ETH_MAINNET_RPC_URL:-}" ]] && eth_main_state="已配置"
[[ -n "${ALCHEMY_MAINNET_RPC_URL:-}" ]] && alc_main_state="已配置"
[[ -n "${TRON_MAINNET_RPC_URL:-}" ]] && tron_main_state="已配置"
[[ -n "${TRON_MAINNET_API_KEY:-}" ]] && tron_key_state="已配置"
echo "[INFO] 环境=production | 模式=${MODE} | 后端=:28080"
echo "[INFO] ETH Mainnet=${eth_main_state} | Alchemy Mainnet=${alc_main_state} | TRON Mainnet=${tron_main_state} | TRON API Key=${tron_key_state}"

# 生产构建：Go 独立二进制 + 前端静态资源 web/dist。
# Build production Go binary and static Vue frontend bundle.
if [[ "$SKIP_BUILD" == false ]]; then
  echo "[INFO] 正在编译 Go 生产二进制 ./bin/multi-chain-indexer ..."
  go build -o "$ROOT_DIR/bin/multi-chain-indexer" ./cmd/indexer

  if [[ "$MODE" != "indexer" ]]; then
    if [[ ! -d "$ROOT_DIR/web/node_modules" ]]; then
      echo "[INFO] 正在安装前端依赖 (npm ci)..."
      (cd "$ROOT_DIR/web" && npm ci)
    fi
    echo "[INFO] 正在构建前端静态资源 web/dist ..."
    (cd "$ROOT_DIR/web" && npm run build)
  fi
fi

if [[ "$MODE" != "indexer" ]]; then
  echo "[INFO] 前端静态产物已就绪: $ROOT_DIR/web/dist（生产建议通过 Nginx / Caddy 托管并反代 /api /healthz /metrics 至 :28080）"
fi

# 可选：--preview 参数下同时拉起 vite preview 供内网快速验收。
# Optional --preview launches vite preview alongside the backend binary.
if [[ "$PREVIEW_WEB" == true && "$MODE" != "indexer" ]]; then
  BACKEND_PID=""
  FRONTEND_PID=""
  cleanup() {
    echo ""
    echo "[INFO] 正在优雅停止生产预览服务..."
    [[ -n "$FRONTEND_PID" ]] && kill "$FRONTEND_PID" 2>/dev/null || true
    if [[ -n "$BACKEND_PID" ]] && kill -0 "$BACKEND_PID" 2>/dev/null; then
      kill -TERM "$BACKEND_PID" 2>/dev/null || true
      wait "$BACKEND_PID" 2>/dev/null || true
    fi
    [[ -n "$FRONTEND_PID" ]] && wait "$FRONTEND_PID" 2>/dev/null || true
  }
  trap cleanup INT TERM EXIT

  "$ROOT_DIR/bin/multi-chain-indexer" --mode="$MODE" --config configs/production.yaml &
  BACKEND_PID=$!
  (cd "$ROOT_DIR/web" && npm run preview -- --host 0.0.0.0 --port 4173) &
  FRONTEND_PID=$!
  echo "[INFO] 前端预览地址: http://localhost:4173（按 Ctrl+C 同时停止）"
  wait "$BACKEND_PID" "$FRONTEND_PID"
  exit 0
fi

# 常规生产模式：使用 exec 直接接管 PID 1，确保容器/systemd 信号直达 Go 进程。
# Standard production launch via exec so OS signals go directly to the Go binary.
exec "$ROOT_DIR/bin/multi-chain-indexer" --mode="$MODE" --config configs/production.yaml

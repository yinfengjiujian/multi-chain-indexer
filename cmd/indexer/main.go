package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/app"
)

// main 只负责解析命令行参数、监听退出信号并调用 bootstrap.go 中的 run 启动服务。
// main parses CLI flags, sets up signal handling, and delegates startup to run in bootstrap.go.
func main() {
	modeFlag := flag.String("mode", string(app.ModeAll), "runtime mode: all | indexer | api")
	configFlag := flag.String("config", "configs/test.yaml", "environment YAML config path")
	baseConfigFlag := flag.String("base-config", "configs/config.yaml", "base defaults YAML config path")
	flag.Parse()

	mode, err := app.ParseMode(*modeFlag)
	if err != nil {
		slog.Error("invalid mode flag", "err", err)
		os.Exit(1)
	}

	// 创建可被 Ctrl+C / docker stop 自动取消的根上下文，实现优雅停机。
	// Create a root context canceled on SIGINT or SIGTERM for graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, stop, mode, *baseConfigFlag, *configFlag); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("indexer exited with error", "err", err)
		os.Exit(1)
	}
	slog.Info("graceful shutdown complete")
}

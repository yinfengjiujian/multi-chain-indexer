package scheduler

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// TestSchedulerConcurrentIsolationAndShutdown 验证多链并发调度、单链故障隔离与优雅停机。
// TestSchedulerConcurrentIsolationAndShutdown verifies concurrent multi-chain execution, error isolation, and graceful shutdown.
func TestSchedulerConcurrentIsolationAndShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var okCalls atomic.Int32
	var failCalls atomic.Int32
	var errCount atomic.Int32

	s, err := New(nil,
		Worker{
			Network:      "ethereum-sepolia",
			PollInterval: 5 * time.Millisecond,
			SyncOnce: func(context.Context) (uint64, error) {
				if okCalls.Add(1) >= 3 {
					cancel()
				}
				return 1, nil
			},
		},
		Worker{
			Network:      "base-sepolia",
			PollInterval: 5 * time.Millisecond,
			SyncOnce: func(context.Context) (uint64, error) {
				failCalls.Add(1)
				return 0, errors.New("temporary rpc error")
			},
			OnError: func(error) {
				errCount.Add(1)
			},
		},
	)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	if err := s.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if okCalls.Load() < 3 {
		t.Fatalf("expected ethereum-sepolia >= 3 calls, got %d", okCalls.Load())
	}
	if failCalls.Load() == 0 || errCount.Load() == 0 {
		t.Fatalf("expected failing worker isolated and recorded, calls=%d errs=%d", failCalls.Load(), errCount.Load())
	}

	if _, err := New(nil); err == nil {
		t.Fatal("expected error for empty workers")
	}
	if _, err := New(nil, Worker{Network: "broken"}); err == nil {
		t.Fatal("expected error for nil SyncOnce")
	}
}

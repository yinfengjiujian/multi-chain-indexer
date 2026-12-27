package migrations_test

import (
	"context"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/migrations"
)

// fakeExecutor 记录已执行 SQL 与版本号，验证版本化迁移幂等不重跑。
// fakeExecutor records executed scripts and versions for dependency-free migration tests.
type fakeExecutor struct {
	executed []string
	applied  map[string]bool
}

func (f *fakeExecutor) Exec(_ context.Context, sql string) error {
	f.executed = append(f.executed, sql)
	return nil
}

func (f *fakeExecutor) AppliedVersions(_ context.Context) (map[string]bool, error) {
	cp := make(map[string]bool, len(f.applied))
	for k, v := range f.applied {
		cp[k] = v
	}
	return cp, nil
}

func (f *fakeExecutor) MarkApplied(_ context.Context, version string) error {
	f.applied[version] = true
	return nil
}

// TestApplyAllIsIdempotent 验证首次运行按序执行全部脚本，再次运行跳过已记录版本。
// TestApplyAllIsIdempotent verifies all embedded scripts run once in order and are skipped on re-run.
func TestApplyAllIsIdempotent(t *testing.T) {
	list, err := migrations.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) < 5 {
		t.Fatalf("expected at least 5 embedded migrations, got %d", len(list))
	}
	if list[0].Version != "001_init_core.sql" {
		t.Fatalf("expected 001_init_core.sql first, got %s", list[0].Version)
	}

	exec := &fakeExecutor{applied: make(map[string]bool)}
	n1, err := migrations.ApplyAll(context.Background(), exec)
	if err != nil {
		t.Fatalf("first ApplyAll: %v", err)
	}
	if n1 != len(list) {
		t.Fatalf("expected %d applied, got %d", len(list), n1)
	}

	// 第二次运行必须跳过全部已完成版本。
	// Second run must skip every already-applied version.
	n2, err := migrations.ApplyAll(context.Background(), exec)
	if err != nil {
		t.Fatalf("second ApplyAll: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("expected 0 applied on re-run, got %d", n2)
	}
}

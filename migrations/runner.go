package migrations

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

// Migration 描述单个已按文件名排序的嵌入式 SQL 迁移脚本。
// Migration represents a single embedded SQL script sorted by filename.
type Migration struct {
	// 迁移版本号（如 "001_init_core.sql"）。
	// Migration version identifier (filename).
	Version string
	// SQL 脚本全文内容。
	// Full SQL script contents.
	SQL string
}

// Executor 抽象版本化迁移所需的最小数据库执行能力（解耦 pgxpool 便于单测）。
// Executor abstracts the minimal SQL execution hooks required by ApplyAll.
type Executor interface {
	Exec(ctx context.Context, sql string) error
	AppliedVersions(ctx context.Context) (map[string]bool, error)
	MarkApplied(ctx context.Context, version string) error
}

// List 按字典序返回 embed.FS 中全部 *.sql 迁移脚本。
// List returns all embedded *.sql migrations sorted ascending by filename.
func List() ([]Migration, error) {
	entries, err := fs.ReadDir(Files, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".sql") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := make([]Migration, 0, len(names))
	for _, name := range names {
		data, err := fs.ReadFile(Files, name)
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", name, err)
		}
		out = append(out, Migration{Version: name, SQL: string(data)})
	}
	return out, nil
}

// EnsureMigrationsTableSQL 创建 schema_migrations 版本记录表（幂等）。
// EnsureMigrationsTableSQL creates the schema_migrations tracking table idempotently.
const EnsureMigrationsTableSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE schema_migrations IS '数据库迁移版本记录表，防止重复执行已完成的 SQL 脚本';
COMMENT ON COLUMN schema_migrations.version IS '已执行的迁移脚本文件名（如 001_init_core.sql）';
COMMENT ON COLUMN schema_migrations.applied_at IS '首次执行时间（UTC）';
`

// ApplyAll 按文件名顺序执行所有尚未记录在 schema_migrations 中的嵌入式 SQL 脚本，返回本次新执行数量。
// ApplyAll applies every embedded SQL migration not yet recorded in schema_migrations and returns the applied count.
func ApplyAll(ctx context.Context, exec Executor) (int, error) {
	if err := exec.Exec(ctx, EnsureMigrationsTableSQL); err != nil {
		return 0, fmt.Errorf("ensure schema_migrations: %w", err)
	}
	applied, err := exec.AppliedVersions(ctx)
	if err != nil {
		return 0, fmt.Errorf("load applied migration versions: %w", err)
	}
	list, err := List()
	if err != nil {
		return 0, err
	}
	count := 0
	for _, m := range list {
		if applied[m.Version] {
			continue
		}
		if err := exec.Exec(ctx, m.SQL); err != nil {
			return count, fmt.Errorf("apply migration %q: %w", m.Version, err)
		}
		if err := exec.MarkApplied(ctx, m.Version); err != nil {
			return count, fmt.Errorf("record migration %q: %w", m.Version, err)
		}
		count++
	}
	return count, nil
}

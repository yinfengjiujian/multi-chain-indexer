package migrations

import _ "embed"

// InitSQL 保存幂等初始化建表 SQL，供 PostgreSQL 存储层启动时自动执行。
// InitSQL holds the idempotent initial schema SQL executed automatically by the PostgreSQL store on startup.
//
//go:embed 001_init.sql
var InitSQL string

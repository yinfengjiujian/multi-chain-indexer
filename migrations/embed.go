package migrations

import _ "embed"

// CoreV2SQL 保存多链公共核心表幂等建表 SQL，供 IngestPostgresStore 启动时自动执行。
// CoreV2SQL holds the idempotent multi-chain core schema SQL executed by IngestPostgresStore on startup.
//
//go:embed 001_init_core.sql
var CoreV2SQL string

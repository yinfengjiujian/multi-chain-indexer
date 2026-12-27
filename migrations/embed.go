package migrations

import "embed"

// Files 通过 embed.FS 自动打包 migrations 目录下全部 *.sql 文件；
// 以后新增 006_xxx.sql 等版本脚本无需再改动任何 Go 代码。
// Files embeds all *.sql migration scripts under migrations/ so new scripts require zero Go code changes.
//
//go:embed *.sql
var Files embed.FS

// CoreV2SQL 保存多链公共核心表幂等建表 SQL（保留兼容导出）。
// CoreV2SQL holds the idempotent multi-chain core schema SQL (kept exported for compatibility).
//
//go:embed 001_init_core.sql
var CoreV2SQL string

// PlatformV2SQL 保存平台扩展表（监听地址、Webhook 与 DLQ 死信队列）幂等建表 SQL。
// PlatformV2SQL holds the idempotent platform extension schema SQL (watched addresses, webhooks, DLQ).
//
//go:embed 002_platform_tables.sql
var PlatformV2SQL string

// BackfillV2SQL 保存历史回填任务表幂等建表 SQL。
// BackfillV2SQL holds the idempotent historical backfill job table SQL.
//
//go:embed 003_backfill_jobs.sql
var BackfillV2SQL string

// SyncGapV2SQL 保存同步缺口登记表幂等建表 SQL。
// SyncGapV2SQL holds the idempotent sync gap registry table SQL.
//
//go:embed 004_sync_gaps.sql
var SyncGapV2SQL string

// TransferGlobalUniqueV2SQL 保存 chain_transfer 跨任务全局唯一索引幂等迁移 SQL。
// TransferGlobalUniqueV2SQL holds the idempotent global canonical transfer unique index SQL.
//
//go:embed 005_transfer_global_unique.sql
var TransferGlobalUniqueV2SQL string

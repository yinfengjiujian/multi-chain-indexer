//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	coreerrors "github.com/yinfengjiujian/multi-chain-indexer/internal/core/errors"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/postgres"
)

// TestPostgresStoreEndToEnd 连接真实 PostgreSQL 验证防混库、任务落表、幂等写入、级联回滚、Keyset 分页与建议锁互斥。
// TestPostgresStoreEndToEnd verifies identity checks, task sync, idempotency, cascade rollback, keyset paging, and advisory locks against real PostgreSQL.
func TestPostgresStoreEndToEnd(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("TEST_DATABASE_DSN not set; skipping PostgreSQL integration test")
	}

	ctx := context.Background()
	st, err := postgres.NewIngestPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewIngestPostgresStore failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	// 使用独立测试网络名，并在测试结束时精确清理，绝不触碰真实 Sepolia 数据。
	// Use an isolated network key and clean up only this test network on exit.
	testNet := fmt.Sprintf("integration-test-%d", time.Now().UnixNano())
	cleanupPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open cleanup pool: %v", err)
	}
	defer cleanupPool.Close()

	ident := model.NetworkIdentity{
		ChainType:     model.ChainTypeEVM,
		Network:       testNet,
		NativeChainID: "999999",
		GenesisHash:   "0xintegration_genesis",
	}
	netID, err := st.EnsureNetwork(ctx, ident)
	if err != nil {
		t.Fatalf("EnsureNetwork failed: %v", err)
	}
	defer func() {
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM indexer_cursor WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM indexer_task WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM sync_gap WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM chain_block WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM chain_token WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM chain_network WHERE id = $1`, int64(netID))
	}()

	// 1. 验证防混库强校验：相同 network 但不同 chain_id 必须返回 ErrNetworkMismatch。
	// 1. Verify anti-mixup guard returns ErrNetworkMismatch on chain_id conflict.
	if _, err := st.EnsureNetwork(ctx, model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: testNet, NativeChainID: "1",
	}); !errors.Is(err, coreerrors.ErrNetworkMismatch) {
		t.Fatalf("expected ErrNetworkMismatch, got %v", err)
	}

	// 2. 验证任务声明幂等同步写入 indexer_task 表。
	// 2. Verify SyncTasks idempotently upserts indexer_task rows.
	tasks := []model.TaskSpec{
		{TaskKey: "it_erc20", DecoderName: "erc20_transfer", DecoderVersion: "v1", ScopeName: "full", Enabled: true},
		{TaskKey: "it_erc721", DecoderName: "erc721_transfer", DecoderVersion: "v1", ScopeName: "full", Enabled: true},
	}
	if err := st.SyncTasks(ctx, netID, tasks); err != nil {
		t.Fatalf("SyncTasks failed: %v", err)
	}
	if err := st.SyncTasks(ctx, netID, tasks); err != nil {
		t.Fatalf("second SyncTasks failed: %v", err)
	}
	var taskCount int
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM indexer_task WHERE chain_network_id = $1`, int64(netID)).Scan(&taskCount); err != nil || taskCount != 2 {
		t.Fatalf("expected 2 indexer_task rows, got %d err=%v", taskCount, err)
	}

	// 3. 验证单事务写入 + 重复批次幂等防重（含 uint256 大金额无精度损失）。
	// 3. Verify atomic batch writes and idempotent duplicate replay with exact uint256 amounts.
	hugeAmount, _ := new(big.Int).SetString("115792089237316195423570985008687907853269984665640564039457584007913129639935", 10)
	blocks := []model.RawBlock{
		{ChainNetworkID: netID, Height: 100, Hash: "0xh100", ParentHash: "0xh99", Timestamp: 1000, Finality: model.FinalityConfirmed},
		{ChainNetworkID: netID, Height: 101, Hash: "0xh101", ParentHash: "0xh100", Timestamp: 1012, Finality: model.FinalityConfirmed},
	}
	commits := []model.TaskCommit{
		{
			TaskKey: "it_erc20", LastBlock: 101, LastHash: "0xh101",
			Records: []model.DecodedRecord{
				{Kind: "erc20_transfer", Transfer: &model.DecodedTransfer{
					ChainNetworkID: netID, BlockHeight: 100, TxHash: "0xtx1", EventIndex: "0",
					TokenAddress: "0xtok1", FromAddress: "0xa", ToAddress: "0xb", Amount: hugeAmount,
					TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
				}},
				{Kind: "erc20_transfer", Transfer: &model.DecodedTransfer{
					ChainNetworkID: netID, BlockHeight: 101, TxHash: "0xtx2", EventIndex: "1",
					TokenAddress: "0xtok1", FromAddress: "0xb", ToAddress: "0xc", Amount: big.NewInt(42),
					TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
				}},
			},
		},
		{
			TaskKey: "it_erc721", LastBlock: 101, LastHash: "0xh101",
			Records: []model.DecodedRecord{
				{Kind: "erc721_transfer", Transfer: &model.DecodedTransfer{
					ChainNetworkID: netID, BlockHeight: 101, TxHash: "0xtx3", EventIndex: "2",
					TokenAddress: "0xnft1", FromAddress: "0xa", ToAddress: "0xc", Amount: big.NewInt(1),
					TransferType: model.TransferTypeNFT, DecoderName: "erc721_transfer", DecoderVersion: "v1",
				}},
			},
		},
	}
	if err := st.SaveIngestBatch(ctx, netID, blocks, commits); err != nil {
		t.Fatalf("first SaveIngestBatch failed: %v", err)
	}
	if err := st.SaveIngestBatch(ctx, netID, blocks, commits); err != nil {
		t.Fatalf("duplicate SaveIngestBatch failed: %v", err)
	}
	matches := []model.TaskCommit{{TaskKey: "history", Records: commits[0].Records[1:]}}
	for i := 0; i < 2; i++ {
		if n, err := st.SaveBackfillBatch(ctx, netID, blocks, matches); n != 0 || err != nil {
			t.Fatalf("duplicate backfill inserted %d: %v", n, err)
		}
	}
	taskFilter := model.DecodedTransferFilter{ChainNetworkID: netID, TaskKey: "history"}
	hits, err := st.ListDecodedTransfers(ctx, taskFilter)
	if err != nil || len(hits) != 1 || hits[0].TaskKey != "it_erc20" || hits[0].Transfer.TxHash != "0xtx2" ||
		len(hits[0].TaskKeys) != 2 || hits[0].TaskKeys[0] != "history" || hits[0].TaskKeys[1] != "it_erc20" {
		t.Fatalf("unexpected task memberships: %+v err=%v", hits, err)
	}

	// 4. 验证 Keyset 游标分页与 uint256 精度还原。
	// 4. Verify keyset pagination ordering and exact uint256 round-trip precision.
	page1, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 2})
	if err != nil || len(page1) != 2 || page1[0].Transfer.TxHash != "0xtx3" || page1[1].Transfer.TxHash != "0xtx2" {
		t.Fatalf("unexpected page1: %+v err=%v", page1, err)
	}
	page2, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{
		ChainNetworkID: netID, Limit: 2, HasCursor: true,
		CursorBlock: page1[1].Transfer.BlockHeight, CursorID: page1[1].ID,
	})
	if err != nil || len(page2) != 1 || page2[0].Transfer.Amount.Cmp(hugeAmount) != 0 {
		t.Fatalf("unexpected page2 or uint256 precision loss: %+v err=%v", page2, err)
	}

	// 5. 验证 ON DELETE CASCADE 回滚区块 101 后，交易/转账自动级联删除且游标回退到 100。
	// 5. Verify ON DELETE CASCADE removes forked block 101 data and rewinds cursors to 100.
	if err := st.RollbackNetworkFrom(ctx, netID, 101); err != nil {
		t.Fatalf("RollbackNetworkFrom failed: %v", err)
	}
	var memberships int
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM chain_transfer_task WHERE transfer_id = $1`, hits[0].ID).Scan(&memberships); err != nil || memberships != 0 {
		t.Fatalf("orphan task memberships after rollback: %d (%v)", memberships, err)
	}
	tipH, tipHash, ok, err := st.GetNetworkCursor(ctx, netID)
	if err != nil || !ok || tipH != 100 || tipHash != "0xh100" {
		t.Fatalf("unexpected cursor after rollback: ok=%v h=%d hash=%q err=%v", ok, tipH, tipHash, err)
	}
	remaining, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 10})
	if err != nil || len(remaining) != 1 || remaining[0].Transfer.TxHash != "0xtx1" {
		t.Fatalf("expected only block 100 transfer after cascade rollback, got %+v err=%v", remaining, err)
	}
	var reorgEvents int64
	if err := cleanupPool.QueryRow(ctx, `SELECT reorg_events FROM indexer_cursor WHERE chain_network_id = $1 AND task_key = 'it_erc20'`, int64(netID)).Scan(&reorgEvents); err != nil || reorgEvents != 1 {
		t.Fatalf("expected reorg_events=1, got %d err=%v", reorgEvents, err)
	}

	// 5.5 验证 ListTaskOverviews 联表查询任务与游标、reorg_events。
	// 5.5 Verify ListTaskOverviews LEFT JOINs tasks, cursors, and reorg counts.
	overviews, err := st.ListTaskOverviews(ctx, netID)
	if err != nil || len(overviews) != 2 || overviews[0].LastScannedHeight != 100 || overviews[0].ReorgEvents != 1 {
		t.Fatalf("unexpected task overviews: %+v err=%v", overviews, err)
	}

	// 6. 验证专属连接会话级建议锁互斥：第二把锁必须返回 ErrLockHeld，释放后可重新获取。
	// 6. Verify session advisory lock mutual exclusion on dedicated connections.
	lockKey := int64(900000000) + int64(netID)
	lock1, err := st.AcquireAdvisoryLock(ctx, lockKey)
	if err != nil {
		t.Fatalf("first AcquireAdvisoryLock failed: %v", err)
	}
	if _, err := st.AcquireAdvisoryLock(ctx, lockKey); !errors.Is(err, coreerrors.ErrLockHeld) {
		_ = lock1.Release(ctx)
		t.Fatalf("expected ErrLockHeld for concurrent lock, got %v", err)
	}
	if err := lock1.Release(ctx); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	lock2, err := st.AcquireAdvisoryLock(ctx, lockKey)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	if err := lock2.Release(ctx); err != nil {
		t.Fatalf("second Release failed: %v", err)
	}

	// 7. 验证代币元数据更新与待补全列表查询，以及 002 平台扩展表均已自动创建。
	// 7. Verify token metadata updates/queries and that 002 platform tables were applied.
	pending, err := st.ListPendingTokens(ctx, netID, 10)
	if err != nil || len(pending) != 1 || pending[0] != "0xtok1" {
		t.Fatalf("unexpected pending tokens: %+v err=%v", pending, err)
	}
	if err := st.UpdateTokenMeta(ctx, netID, model.TokenMeta{
		ContractAddress: "0xtok1", Symbol: "USDC", Name: "USD Coin", Decimals: 6, TokenType: "ERC20",
	}); err != nil {
		t.Fatalf("UpdateTokenMeta failed: %v", err)
	}
	enriched, err := st.ListDecodedTransfers(ctx, model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 10})
	if err != nil || len(enriched) != 1 || enriched[0].Transfer.TokenSymbol != "USDC" || enriched[0].Transfer.TokenDecimals != 6 {
		t.Fatalf("expected enriched USDC metadata from Postgres, got %+v err=%v", enriched, err)
	}
	for _, tbl := range []string{"watched_address", "webhook_endpoint", "webhook_delivery", "failed_events"} {
		var exists bool
		if err := cleanupPool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "public."+tbl).Scan(&exists); err != nil || !exists {
			t.Fatalf("expected platform table %s to exist, exists=%v err=%v", tbl, exists, err)
		}
	}

	// 8. 验证平台表读写：监听地址增量游标、Webhook 投递状态流转与 DLQ 死信写入。
	// 8. Verify platform table helpers: watched_address cursor reload, webhook delivery queue, and DLQ writes.
	defer func() {
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM failed_events WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM webhook_endpoint WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM watched_address WHERE chain_network_id = $1`, int64(netID))
	}()
	if _, err := cleanupPool.Exec(ctx,
		`INSERT INTO watched_address (chain_network_id, address, label, is_enabled) VALUES ($1, '0xwatch1', 'vip', TRUE)`,
		int64(netID),
	); err != nil {
		t.Fatalf("insert watched_address failed: %v", err)
	}
	waRows, err := st.ListWatchedAddressUpdatesSince(ctx, netID, 0, 10)
	if err != nil || len(waRows) != 1 || waRows[0].Address != "0xwatch1" || !waRows[0].Enabled {
		t.Fatalf("unexpected watched address updates: %+v err=%v", waRows, err)
	}

	var epID, delID int64
	if err := cleanupPool.QueryRow(ctx,
		`INSERT INTO webhook_endpoint (chain_network_id, name, url, secret_env_key, is_enabled)
		 VALUES ($1, 'it-ep', 'https://example.invalid/hook', 'IT_WH_SECRET', TRUE) RETURNING id`,
		int64(netID),
	).Scan(&epID); err != nil {
		t.Fatalf("insert webhook_endpoint failed: %v", err)
	}
	if err := cleanupPool.QueryRow(ctx,
		`INSERT INTO webhook_delivery (endpoint_id, chain_network_id, task_key, event_id, payload, status)
		 VALUES ($1, $2, 'it_erc20', 'evt-it-1', '{"ok":true}'::jsonb, 'pending') RETURNING id`,
		epID, int64(netID),
	).Scan(&delID); err != nil {
		t.Fatalf("insert webhook_delivery failed: %v", err)
	}
	due, err := st.ListDueWebhookDeliveries(ctx, netID, 10)
	if err != nil || len(due) != 1 || due[0].ID != delID || due[0].SecretEnvKey != "IT_WH_SECRET" {
		t.Fatalf("unexpected due webhook deliveries: %+v err=%v", due, err)
	}
	if err := st.UpdateWebhookDeliveryResult(ctx, delID, "delivered", 1, 200, "", nil); err != nil {
		t.Fatalf("UpdateWebhookDeliveryResult failed: %v", err)
	}
	dueAfter, err := st.ListDueWebhookDeliveries(ctx, netID, 10)
	if err != nil || len(dueAfter) != 0 {
		t.Fatalf("expected 0 due deliveries after mark delivered, got %+v err=%v", dueAfter, err)
	}

	if err := st.RecordFailedEvent(ctx, postgres.FailedEventRecord{
		ChainNetworkID: netID, TaskKey: "it_erc20", BlockNumber: 100, TxHash: "0xbadtx", EventIndex: "0",
		DecoderName: "erc20_transfer", DecoderVersion: "v1", ErrorMessage: "bad log", RawPayload: map[string]any{"k": "v"},
	}); err != nil {
		t.Fatalf("RecordFailedEvent failed: %v", err)
	}
	var dlqCount int
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM failed_events WHERE chain_network_id = $1`, int64(netID)).Scan(&dlqCount); err != nil || dlqCount != 1 {
		t.Fatalf("expected 1 failed_events row, got %d err=%v", dlqCount, err)
	}

	// 9. 验证 ports.AdminStore 全部 CRUD SQL（监听地址、Webhook 端点/投递重试与死信状态流转）。
	// 9. Verify ports.AdminStore CRUD SQL against real PostgreSQL.
	waCreated, err := st.CreateWatchedAddress(ctx, netID, "0xAdMiN", "ops", true)
	if err != nil || waCreated.Address != "0xadmin" {
		t.Fatalf("CreateWatchedAddress failed: %+v err=%v", waCreated, err)
	}
	newLabel := "ops-paused"
	newDisabled := false
	waUpdated, err := st.UpdateWatchedAddress(ctx, netID, waCreated.ID, &newLabel, &newDisabled)
	if err != nil || waUpdated.Label != "ops-paused" || waUpdated.Enabled {
		t.Fatalf("UpdateWatchedAddress failed: %+v err=%v", waUpdated, err)
	}
	waList, err := st.ListWatchedAddresses(ctx, netID)
	if err != nil || len(waList) < 1 {
		t.Fatalf("ListWatchedAddresses failed: len=%d err=%v", len(waList), err)
	}
	if err := st.DeleteWatchedAddress(ctx, netID, waCreated.ID); err != nil {
		t.Fatalf("DeleteWatchedAddress failed: %v", err)
	}

	epCreated, err := st.CreateWebhookEndpoint(ctx, model.WebhookEndpoint{
		ChainNetworkID: netID, Name: "admin-ep", URL: "https://example.invalid/admin",
		SecretEnvKey: "ADMIN_WH_SECRET", Events: []string{"transfer"}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint failed: %v", err)
	}
	epList, err := st.ListWebhookEndpoints(ctx, netID)
	if err != nil || len(epList) < 1 {
		t.Fatalf("ListWebhookEndpoints failed: len=%d err=%v", len(epList), err)
	}
	newURL := "https://example.invalid/admin-v2"
	if _, err := st.UpdateWebhookEndpoint(ctx, netID, epCreated.ID, &newURL, nil, nil, &newDisabled); err != nil {
		t.Fatalf("UpdateWebhookEndpoint failed: %v", err)
	}
	delList, err := st.ListWebhookDeliveries(ctx, netID, "delivered", 10)
	if err != nil || len(delList) != 1 {
		t.Fatalf("ListWebhookDeliveries failed: len=%d err=%v", len(delList), err)
	}
	if err := st.RetryWebhookDelivery(ctx, netID, delList[0].ID); err != nil {
		t.Fatalf("RetryWebhookDelivery failed: %v", err)
	}
	if err := st.DeleteWebhookEndpoint(ctx, netID, epCreated.ID); err != nil {
		t.Fatalf("DeleteWebhookEndpoint failed: %v", err)
	}

	dlqList, err := st.ListFailedEvents(ctx, netID, "open", 10)
	if err != nil || len(dlqList) != 1 {
		t.Fatalf("ListFailedEvents failed: len=%d err=%v", len(dlqList), err)
	}
	if err := st.UpdateFailedEventStatus(ctx, netID, dlqList[0].ID, "ignored"); err != nil {
		t.Fatalf("UpdateFailedEventStatus failed: %v", err)
	}

	// 10. 验证 003_backfill_jobs.sql 与 ports.BackfillStore 全部 CRUD SQL（绝不触碰 indexer_cursor）。
	// 10. Verify 003_backfill_jobs.sql and BackfillStore CRUD without modifying indexer_cursor.
	var bfTableExists bool
	if err := cleanupPool.QueryRow(ctx, `SELECT to_regclass('public.backfill_job') IS NOT NULL`).Scan(&bfTableExists); err != nil || !bfTableExists {
		t.Fatalf("expected backfill_job table to exist, exists=%v err=%v", bfTableExists, err)
	}
	defer func() {
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM backfill_job WHERE chain_network_id = $1`, int64(netID))
	}()
	bfJob, err := st.CreateBackfillJob(ctx, model.BackfillJob{
		ChainNetworkID: netID, Mode: model.BackfillModeRPCRange, TaskKey: "it_bf",
		Addresses: []string{"0xAbC"}, Categories: []string{"erc20"}, FromHeight: 100, ToHeight: 100,
	})
	if err != nil || bfJob.Addresses[0] != "0xabc" || bfJob.Status != model.BackfillStatusPending {
		t.Fatalf("CreateBackfillJob failed: %+v err=%v", bfJob, err)
	}
	claimed, err := st.ClaimNextBackfillJob(ctx, netID)
	if err != nil || claimed == nil || claimed.ID != bfJob.ID || claimed.Status != model.BackfillStatusRunning {
		t.Fatalf("ClaimNextBackfillJob failed: %+v err=%v", claimed, err)
	}
	bfInserted, err := st.SaveBackfillBatch(ctx, netID, blocks[:1], []model.TaskCommit{{
		TaskKey: "it_bf",
		Records: []model.DecodedRecord{{Kind: "erc20_transfer", Transfer: &model.DecodedTransfer{
			ChainNetworkID: netID, BlockHeight: 100, TxHash: "0xbf_tx", EventIndex: "9",
			TokenAddress: "0xtok1", FromAddress: "0xabc", ToAddress: "0xdef", Amount: big.NewInt(77),
			TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
		}}},
	}})
	if err != nil || bfInserted != 1 {
		t.Fatalf("SaveBackfillBatch failed: inserted=%d err=%v", bfInserted, err)
	}
	if err := st.UpdateBackfillProgress(ctx, bfJob.ID, model.BackfillProgress{
		Status: model.BackfillStatusCompleted, FromHeight: 100, ToHeight: 100, CurrentHeight: 100, ScannedDelta: 1, InsertedDelta: bfInserted,
	}); err != nil {
		t.Fatalf("UpdateBackfillProgress failed: %v", err)
	}
	doneBF, err := st.GetBackfillJob(ctx, netID, bfJob.ID)
	if err != nil || doneBF.Status != model.BackfillStatusCompleted || doneBF.InsertedCount != 1 {
		t.Fatalf("unexpected completed backfill job: %+v err=%v", doneBF, err)
	}

	// 同一事件跨任务去重；相同内容但不同日志位置的回填记录必须保留。
	// Skip the existing event across tasks but retain an identical payload at another log index.
	dupInserted, err := st.SaveBackfillBatch(ctx, netID, blocks[:1], []model.TaskCommit{{
		TaskKey: "it_bf_dup",
		Records: []model.DecodedRecord{
			{Kind: "erc20_transfer", Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 100, TxHash: "0xtx1", EventIndex: "0",
				TokenAddress: "0xtok1", FromAddress: "0xa", ToAddress: "0xb", Amount: hugeAmount,
				TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
			}},
			{Kind: "alchemy_erc20", Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 100, TxHash: "0xtx1", EventIndex: "1",
				TokenAddress: "0xtok1", FromAddress: "0xa", ToAddress: "0xb", Amount: hugeAmount,
				TransferType: model.TransferTypeToken, DecoderName: "alchemy_erc20", DecoderVersion: "v1",
			}},
		},
	}})
	if err != nil || dupInserted != 1 {
		t.Fatalf("dedup SaveBackfillBatch failed: inserted=%d err=%v", dupInserted, err)
	}
	var dupCount int
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM chain_transfer WHERE chain_network_id = $1 AND task_key = 'it_bf_dup'`, int64(netID)).Scan(&dupCount); err != nil || dupCount != 1 {
		t.Fatalf("expected one distinct backfilled log under it_bf_dup, got %d err=%v", dupCount, err)
	}

	// 11. 验证 sync_gap 相邻区间自动合并与状态流转。
	// 11. Verify sync_gap coalescing for adjacent open gaps and status transitions.
	g1, err := st.RecordSyncGap(ctx, model.SyncGap{ChainNetworkID: netID, FromHeight: 500, ToHeight: 509, Reason: "4444 pruned"})
	if err != nil {
		t.Fatalf("RecordSyncGap g1 failed: %v", err)
	}
	g2, err := st.RecordSyncGap(ctx, model.SyncGap{ChainNetworkID: netID, FromHeight: 510, ToHeight: 519, Reason: "4444 pruned"})
	if err != nil || g2.ID != g1.ID || g2.FromHeight != 500 || g2.ToHeight != 519 {
		t.Fatalf("expected coalesced gap [500,519] id=%d, got %+v err=%v", g1.ID, g2, err)
	}
	if err := st.UpdateSyncGapStatus(ctx, netID, g1.ID, model.GapStatusResolved, &bfJob.ID); err != nil {
		t.Fatalf("UpdateSyncGapStatus failed: %v", err)
	}
	resolvedGaps, err := st.ListSyncGaps(ctx, netID, "resolved", 10)
	if err != nil || len(resolvedGaps) != 1 || resolvedGaps[0].BackfillJobID == nil || *resolvedGaps[0].BackfillJobID != bfJob.ID {
		t.Fatalf("unexpected resolved gaps: %+v err=%v", resolvedGaps, err)
	}

	// 12. 旧的不透明 Alchemy 行不能屏蔽随后实时扫描的规范位置。
	// 12. A legacy opaque Alchemy row must not suppress a canonical log during subsequent live ingest.
	revInserted, err := st.SaveBackfillBatch(ctx, netID, blocks[:1], []model.TaskCommit{{
		TaskKey: "it_bf_first",
		Records: []model.DecodedRecord{{
			Kind: "alchemy_erc20",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 100, TxHash: "0xtx_rev", EventIndex: "alc:legacy:0",
				TokenAddress: "0xtok1", FromAddress: "0xa", ToAddress: "0xb", Amount: big.NewInt(77),
				TransferType: model.TransferTypeToken, DecoderName: "alchemy_erc20", DecoderVersion: "v1",
			},
		}},
	}})
	if err != nil || revInserted != 1 {
		t.Fatalf("reverse backfill failed: inserted=%d err=%v", revInserted, err)
	}

	// 13. 验证命中启用中的 watched_address 自动在同一事务内写入 webhook_delivery（跳过未订阅端点和重复转账）。
	// 13. Verify watched_address hits atomically enqueue webhook_delivery rows while skipping unsubscribed endpoints and duplicates.
	if _, err := st.CreateWatchedAddress(ctx, netID, "0xHookTarget", "merchant", true); err != nil {
		t.Fatalf("CreateWatchedAddress failed: %v", err)
	}
	epTransfer, err := st.CreateWebhookEndpoint(ctx, model.WebhookEndpoint{
		ChainNetworkID: netID, Name: "it-wh-transfer", URL: "https://example.com/transfer", Events: []string{"transfer"}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint transfer failed: %v", err)
	}
	epReorg, err := st.CreateWebhookEndpoint(ctx, model.WebhookEndpoint{
		ChainNetworkID: netID, Name: "it-wh-reorg", URL: "https://example.com/reorg", Events: []string{"reorg"}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateWebhookEndpoint reorg failed: %v", err)
	}
	defer func() {
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM webhook_delivery WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM webhook_endpoint WHERE chain_network_id = $1`, int64(netID))
		_, _ = cleanupPool.Exec(ctx, `DELETE FROM watched_address WHERE chain_network_id = $1`, int64(netID))
	}()
	hookCommit := []model.TaskCommit{{
		TaskKey: "it_erc20", LastBlock: 100, LastHash: "0xh100",
		Records: []model.DecodedRecord{{
			Kind: "erc20_transfer",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 100, TxHash: "0xtx_hook", EventIndex: "5",
				TokenAddress: "0xtok1", FromAddress: "0xother", ToAddress: "0xhooktarget", Amount: big.NewInt(123),
				TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
			},
		}},
	}}
	if err := st.SaveIngestBatch(ctx, netID, blocks[:1], hookCommit); err != nil {
		t.Fatalf("SaveIngestBatch hook failed: %v", err)
	}
	// 同笔转账再经回填写入应跳过且不重复入队 webhook_delivery。
	// Re-writing the same transfer via backfill must skip and not duplicate webhook_delivery.
	hookDupInserted, err := st.SaveBackfillBatch(ctx, netID, blocks[:1], hookCommit)
	if err != nil || hookDupInserted != 0 {
		t.Fatalf("expected 0 inserted for duplicate hookCommit, got %d err=%v", hookDupInserted, err)
	}
	var hookDelCount, reorgDelCount int
	var deliveryID int64
	var eventID string
	if err := cleanupPool.QueryRow(ctx, `SELECT id, event_id FROM webhook_delivery
		WHERE endpoint_id=$1 AND payload->>'txHash'='0xtx_hook'`, epTransfer.ID).Scan(&deliveryID, &eventID); err != nil {
		t.Fatal(err)
	}
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM webhook_delivery WHERE endpoint_id = $1 AND event_id = $2`,
		epTransfer.ID, eventID).Scan(&hookDelCount); err != nil || hookDelCount != 1 {
		t.Fatalf("expected 1 webhook_delivery for it-wh-transfer, got %d err=%v", hookDelCount, err)
	}
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM webhook_delivery WHERE endpoint_id = $1 AND event_id = $2`,
		epReorg.ID, eventID).Scan(&reorgDelCount); err != nil || reorgDelCount != 0 {
		t.Fatalf("expected 0 webhook_delivery for it-wh-reorg, got %d err=%v", reorgDelCount, err)
	}
	if err := st.SaveIngestBatch(ctx, netID, blocks[:1], []model.TaskCommit{{
		TaskKey: "it_erc20", LastBlock: 100, LastHash: "0xh100",
		Records: []model.DecodedRecord{{
			Kind: "erc20_transfer",
			Transfer: &model.DecodedTransfer{
				ChainNetworkID: netID, BlockHeight: 100, TxHash: "0xtx_rev", EventIndex: "0",
				TokenAddress: "0xtok1", FromAddress: "0xa", ToAddress: "0xb", Amount: big.NewInt(77),
				TransferType: model.TransferTypeToken, DecoderName: "erc20_transfer", DecoderVersion: "v1",
			},
		}},
	}}); err != nil {
		t.Fatalf("reverse live ingest failed: %v", err)
	}
	var revCount int
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM chain_transfer WHERE chain_network_id = $1 AND tx_hash = '0xtx_rev'`, int64(netID)).Scan(&revCount); err != nil || revCount != 2 {
		t.Fatalf("expected opaque row and canonical log for 0xtx_rev, got %d err=%v", revCount, err)
	}

	// 直接验证数据库硬唯一索引 uidx_chain_transfer_canonical_event 会拒绝跨 task_key 的同事件插入。
	// Verify uidx_chain_transfer_canonical_event rejects raw cross-task duplicate inserts directly in PostgreSQL.
	_, rawDupErr := cleanupPool.Exec(ctx,
		`INSERT INTO chain_transfer
		 (chain_network_id, block_id, block_number, transaction_id, tx_hash, token_id, task_key,
		  from_address, to_address, amount, transfer_type, event_index, decoder_name, decoder_version)
		 SELECT chain_network_id, block_id, block_number, transaction_id, tx_hash, token_id, 'raw_dup_task',
		        from_address, to_address, amount, transfer_type, event_index, decoder_name, decoder_version
		 FROM chain_transfer
		 WHERE chain_network_id = $1 AND tx_hash = '0xtx1' LIMIT 1`,
		int64(netID),
	)
	if rawDupErr == nil {
		t.Fatalf("expected DB unique index uidx_chain_transfer_canonical_event to reject duplicate cross-task insert")
	}

	t.Run("resume only mounted tasks", func(t *testing.T) {
		// 两个任务均停在 100；仅保留 ERC20 后，连续两批都应从它自己的进度续扫。
		// Both tasks are at 100. Once only ERC20 is mounted, two successive batches must resume from its cursor.
		for want := uint64(100); want < 102; want++ {
			h, hash, found, err := st.GetMountedCursor(ctx, netID, []string{"it_erc20"})
			if err != nil || !found || h != want || hash != fmt.Sprintf("0xh%d", want) {
				t.Fatalf("want mounted cursor at %d, got %d %q found=%t err=%v", want, h, hash, found, err)
			}
			b := model.RawBlock{Height: h + 1, Hash: fmt.Sprintf("0xh%d", h+1), ParentHash: hash, Finality: model.FinalityConfirmed}
			if err := st.SaveIngestBatch(ctx, netID, []model.RawBlock{b}, []model.TaskCommit{{TaskKey: "it_erc20", LastBlock: b.Height, LastHash: b.Hash}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.RollbackNetworkFrom(ctx, netID, 102); err != nil {
			t.Fatal(err)
		}
		h, hash, found, err := st.GetMountedCursor(ctx, netID, []string{"it_erc20", "it_erc721"})
		if err != nil || !found || h != 100 || hash != "0xh100" {
			t.Fatalf("expected lagging task to remain at 100, got %d %q found=%t err=%v", h, hash, found, err)
		}
		for _, keys := range [][]string{nil, {"new-task"}} {
			if _, _, found, err := st.GetMountedCursor(ctx, netID, keys); err != nil || found {
				t.Fatalf("unexpected cursor for %v: found=%t err=%v", keys, found, err)
			}
		}
	})
	t.Run("reorg during webhook dispatch", func(t *testing.T) {
		if ok, err := st.BeginWebhookDispatch(ctx, deliveryID); err != nil || !ok {
			t.Fatalf("begin dispatch: ok=%v err=%v", ok, err)
		}
		if err := st.RollbackNetworkFrom(ctx, netID, 100); err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateWebhookDeliveryResult(ctx, deliveryID, "delivered", 1, 200, "", nil); err != nil {
			t.Fatal(err)
		}
		if ok, err := st.BeginWebhookDispatch(ctx, deliveryID); err != nil || ok {
			t.Fatalf("stale delivery: ok=%v err=%v", ok, err)
		}
		if err := st.RetryWebhookDelivery(ctx, netID, deliveryID); !errors.Is(err, coreerrors.ErrNotFound) {
			t.Fatalf("revoked retry: %v", err)
		}
		var n int
		if err := cleanupPool.QueryRow(ctx, `SELECT count(*) FROM webhook_delivery
			WHERE endpoint_id=$1 AND status='pending' AND payload->>'eventType'='transfer.reverted'
			AND payload->>'revertsEventId'=$2`, epTransfer.ID, eventID).Scan(&n); err != nil || n != 1 {
			t.Fatalf("expected one reversal, got %d err=%v", n, err)
		}
		if err := st.SaveIngestBatch(ctx, netID, blocks[:1], hookCommit); err != nil {
			t.Fatal(err)
		}
		var newID string
		if err := cleanupPool.QueryRow(ctx, `SELECT event_id FROM webhook_delivery WHERE
			endpoint_id=$1 AND payload->>'eventType'='transfer' AND status='pending'`, epTransfer.ID).Scan(&newID); err != nil || newID == eventID {
			t.Fatalf("expected independent re-inclusion: id=%q err=%v", newID, err)
		}
		if err := st.RollbackNetworkFrom(ctx, netID, 100); err != nil {
			t.Fatal(err)
		}
		if err := cleanupPool.QueryRow(ctx, `SELECT count(*) FROM webhook_delivery WHERE
			endpoint_id=$1 AND payload->>'revertsEventId'=$2`, epTransfer.ID, newID).Scan(&n); err != nil || n != 0 {
			t.Fatalf("unsent transfer must not generate reversal, got %d err=%v", n, err)
		}
	})
}

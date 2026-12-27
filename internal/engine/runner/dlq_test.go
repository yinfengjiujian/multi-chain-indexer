package runner_test

import (
	"context"
	"errors"
	"math/big"
	"testing"

	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/model"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/core/ports"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/runner"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/engine/scope"
	"github.com/yinfengjiujian/multi-chain-indexer/internal/storage/memory"
)

type dlqStubAdapter struct{}

func (dlqStubAdapter) ChainType() model.ChainType { return model.ChainTypeEVM }
func (dlqStubAdapter) Network() string            { return "test-net" }
func (dlqStubAdapter) NetworkIdentity(context.Context) (model.NetworkIdentity, error) {
	return model.NetworkIdentity{ChainType: model.ChainTypeEVM, Network: "test-net", NativeChainID: "1"}, nil
}
func (dlqStubAdapter) LatestHeight(context.Context) (uint64, error) { return 10, nil }
func (dlqStubAdapter) Close() error                                 { return nil }

type dlqStubScanner struct {
	blocks []model.RawBlock
	events []model.RawEvent
}

func (s dlqStubScanner) FetchBlocks(context.Context, uint64, uint64) ([]model.RawBlock, error) {
	return s.blocks, nil
}
func (s dlqStubScanner) FetchEvents(context.Context, model.QueryPlan) ([]model.RawEvent, error) {
	return s.events, nil
}

type dlqStubPlanner struct{}

func (dlqStubPlanner) ChainType() model.ChainType { return model.ChainTypeEVM }
func (dlqStubPlanner) BuildPlan(_ context.Context, _ ports.Scope, from, to uint64) (model.QueryPlan, error) {
	return model.QueryPlan{FromHeight: from, ToHeight: to, FullScan: true}, nil
}
func (dlqStubPlanner) Merge(plans []model.QueryPlan) (model.QueryPlan, error) { return plans[0], nil }

type dlqStubFinality struct{}

func (dlqStubFinality) ChainType() model.ChainType                                   { return model.ChainTypeEVM }
func (dlqStubFinality) SafeHead(context.Context, ports.ChainAdapter) (uint64, error) { return 10, nil }
func (dlqStubFinality) VerifyContinuity(_, _ *model.RawBlock) bool                   { return true }

type flakyDecoder struct{}

func (flakyDecoder) Name() string               { return "flaky" }
func (flakyDecoder) Version() string            { return "v1" }
func (flakyDecoder) ChainType() model.ChainType { return model.ChainTypeEVM }
func (flakyDecoder) SupportedTypes() []string   { return nil }
func (flakyDecoder) Decode(_ context.Context, ev *model.RawEvent) ([]model.DecodedRecord, error) {
	if ev.TxHash == "0xbad" {
		return nil, errors.New("poison pill decode error")
	}
	return []model.DecodedRecord{{
		Kind:       "flaky",
		DecoderKey: "evm/flaky@v1",
		Transfer: &model.DecodedTransfer{
			ChainNetworkID: ev.ChainNetworkID,
			BlockHeight:    ev.BlockHeight,
			TxHash:         ev.TxHash,
			EventIndex:     ev.EventIndex,
			TokenAddress:   "0xtoken",
			FromAddress:    "0xfrom",
			ToAddress:      "0xto",
			Amount:         big.NewInt(100),
			TransferType:   model.TransferTypeToken,
			DecoderName:    "flaky",
			DecoderVersion: "v1",
		},
	}}, nil
}

// TestIngestorIsolatesPoisonPillToDLQ 验证启用 FailedEventStore 后单条解码失败会隔离进死信表且不阻塞正常交易落库。
// TestIngestorIsolatesPoisonPillToDLQ verifies poison-pill decode errors are isolated into DLQ while valid events commit.
func TestIngestorIsolatesPoisonPillToDLQ(t *testing.T) {
	st := memory.NewIngestMemoryStore()
	netID, _ := st.EnsureNetwork(context.Background(), model.NetworkIdentity{
		ChainType: model.ChainTypeEVM, Network: "test-net", NativeChainID: "1",
	})
	sc := dlqStubScanner{
		blocks: []model.RawBlock{{ChainNetworkID: netID, Height: 10, Hash: "0xh10", Finality: model.FinalityFinalized}},
		events: []model.RawEvent{
			{ChainNetworkID: netID, BlockHeight: 10, TxHash: "0xbad", EventIndex: "0"},
			{ChainNetworkID: netID, BlockHeight: 10, TxHash: "0xgood", EventIndex: "1"},
		},
	}
	var dlqCalls int
	ing, err := runner.NewIngestor(
		dlqStubAdapter{}, sc, sc, dlqStubPlanner{}, dlqStubPlanner{}, dlqStubFinality{}, st,
		[]runner.TaskBinding{{TaskKey: "t1", StartBlock: 10, Scope: scope.NewFullScope(), Decoder: flakyDecoder{}}},
		runner.IngestorOptions{
			ChainNetworkID:   netID,
			BatchSize:        10,
			StartBlock:       10,
			FailedEventStore: st,
			OnDecodeError:    func(string, error) { dlqCalls++ },
		},
	)
	if err != nil {
		t.Fatalf("NewIngestor: %v", err)
	}
	n, err := ing.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce should not fail when DLQ enabled: %v", err)
	}
	if n != 1 || dlqCalls != 1 {
		t.Fatalf("expected 1 block & 1 DLQ call, got blocks=%d dlq=%d", n, dlqCalls)
	}
	failed, _ := st.ListFailedEvents(context.Background(), netID, "open", 10)
	if len(failed) != 1 || failed[0].TxHash != "0xbad" {
		t.Fatalf("unexpected DLQ rows: %+v", failed)
	}
	transfers, _ := st.ListDecodedTransfers(context.Background(), model.DecodedTransferFilter{ChainNetworkID: netID, Limit: 10})
	if len(transfers) != 1 || transfers[0].Transfer.TxHash != "0xgood" {
		t.Fatalf("expected good transfer to commit, got %+v", transfers)
	}
}

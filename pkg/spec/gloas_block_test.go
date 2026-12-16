package spec

import (
	"testing"

	"github.com/attestantio/go-eth2-client/spec/capella"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/holiman/uint256"
)

// A Gloas builder withdrawal carries BUILDER_INDEX_FLAG (2**40) in the index.
// Counting it against a validator would index far past the registry.
func TestCalculateWithdrawalsSkipsBuilderWithdrawals(t *testing.T) {
	state := AgnosticState{
		Validators: make([]*phase0.Validator, 2),
		Blocks: []*AgnosticBlock{{ExecutionPayload: AgnosticExecutionPayload{Withdrawals: []*capella.Withdrawal{
			{ValidatorIndex: 1, Amount: 7},
			{ValidatorIndex: phase0.ValidatorIndex(BuilderIndexFlag | 3), Amount: 1_000},
		}}}},
	}
	state.CalculateWithdrawals()
	if state.Withdrawals[1] != 7 {
		t.Errorf("validator 1 withdrew %d, want 7", state.Withdrawals[1])
	}
	if state.WithdrawalsNum != 1 || state.TotalWithdrawalsAmount != 7 {
		t.Errorf("counted %d withdrawals / %d gwei, want 1 / 7", state.WithdrawalsNum, state.TotalWithdrawalsAmount)
	}
}

func gloasTestBlock() AgnosticBlock {
	return AgnosticBlock{
		Slot:       10,
		Root:       phase0.Root{0x01},
		Proposed:   true,
		PayloadBid: &gloas.ExecutionPayloadBid{BlockHash: phase0.Hash32{0x02}, BuilderIndex: 5},
	}
}

func TestApplyExecutionPayloadEnvelope(t *testing.T) {
	block := gloasTestBlock()
	if block.HasExecutionPayload() {
		t.Fatal("a Gloas block without its envelope has no payload")
	}
	envelope := &gloas.ExecutionPayloadEnvelope{
		BeaconBlockRoot: block.Root,
		Payload: &gloas.ExecutionPayload{
			BlockHash:     phase0.Hash32{0x02},
			BlockNumber:   42,
			GasUsed:       21_000,
			BaseFeePerGas: uint256.NewInt(9),
			Withdrawals:   []*capella.Withdrawal{{ValidatorIndex: 1, Amount: 3}},
		},
	}
	if err := block.ApplyExecutionPayloadEnvelope(envelope); err != nil {
		t.Fatal(err)
	}
	if !block.HasExecutionPayload() || block.ExecutionPayload.BlockNumber != 42 ||
		block.ExecutionPayload.BaseFeePerGas != 9 || len(block.ExecutionPayload.Withdrawals) != 1 {
		t.Errorf("payload not applied: %+v", block.ExecutionPayload)
	}
}

func TestApplyExecutionPayloadEnvelopeRejectsMismatch(t *testing.T) {
	wrongRoot := gloasTestBlock()
	err := wrongRoot.ApplyExecutionPayloadEnvelope(&gloas.ExecutionPayloadEnvelope{
		BeaconBlockRoot: phase0.Root{0xff},
		Payload:         &gloas.ExecutionPayload{BlockHash: phase0.Hash32{0x02}},
	})
	if err == nil || wrongRoot.PayloadRevealed {
		t.Error("an envelope for another block must be rejected")
	}
	wrongHash := gloasTestBlock()
	err = wrongHash.ApplyExecutionPayloadEnvelope(&gloas.ExecutionPayloadEnvelope{
		BeaconBlockRoot: wrongHash.Root,
		Payload:         &gloas.ExecutionPayload{BlockHash: phase0.Hash32{0x03}},
	})
	if err == nil || wrongHash.PayloadRevealed {
		t.Error("a payload that is not the one the bid committed to must be rejected")
	}
}

func TestExecutionBlockHashUsesBid(t *testing.T) {
	block := gloasTestBlock()
	if block.ExecutionBlockHash() != (phase0.Hash32{0x02}) {
		t.Error("a Gloas block builds the chain to its bid hash, revealed or not")
	}
	pre := AgnosticBlock{ExecutionPayload: AgnosticExecutionPayload{BlockHash: phase0.Hash32{0x07}}}
	if pre.ExecutionBlockHash() != (phase0.Hash32{0x07}) {
		t.Error("a pre-Gloas block builds the chain to its payload hash")
	}
}

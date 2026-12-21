package spec

import (
	"math"
	"testing"

	"github.com/attestantio/go-eth2-client/spec/bellatrix"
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

// A trusted builder may bid value 0 and pay the proposer only on the execution
// layer: the commission counts both parts, in Wei.
func TestBidCommissionWei(t *testing.T) {
	for name, tc := range map[string]struct {
		bid  *gloas.ExecutionPayloadBid
		want string
	}{
		"value only":             {&gloas.ExecutionPayloadBid{Value: 53483840}, "53483840000000000"},
		"execution payment only": {&gloas.ExecutionPayloadBid{ExecutionPayment: 7}, "7000000000"},
		"both":                   {&gloas.ExecutionPayloadBid{Value: 2, ExecutionPayment: 3}, "5000000000"},
		"max of both":            {&gloas.ExecutionPayloadBid{Value: math.MaxUint64, ExecutionPayment: math.MaxUint64}, "36893488147419103230000000000"},
		"no bid":                 {nil, "0"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := BidCommissionWei(tc.bid).String(); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// Builder withdrawals go to t_builder_withdrawals with the flag removed from
// the index, so t_withdrawals never shows a builder as a phantom validator.
func TestSplitWithdrawals(t *testing.T) {
	ws := []*capella.Withdrawal{
		{Index: 10, ValidatorIndex: 864921, Address: bellatrix.ExecutionAddress{0x01}, Amount: 5},
		{Index: 11, ValidatorIndex: phase0.ValidatorIndex(BuilderIndexFlag | 30), Address: bellatrix.ExecutionAddress{0x02}, Amount: 53483840},
		nil,
		{Index: 12, ValidatorIndex: phase0.ValidatorIndex(BuilderIndexFlag), Address: bellatrix.ExecutionAddress{0x03}, Amount: 7},
	}
	validators, builders := SplitWithdrawals(4600673, ws)

	if len(validators) != 1 || validators[0].ValidatorIndex != 864921 || validators[0].Slot != 4600673 || validators[0].Index != 10 {
		t.Errorf("validator withdrawals = %+v, want only validator 864921 at index 10", validators)
	}
	if len(builders) != 2 {
		t.Fatalf("got %d builder withdrawals, want 2", len(builders))
	}
	if b := builders[0]; b.BuilderIndex != 30 || b.Index != 11 || b.Amount != 53483840 || b.Slot != 4600673 || b.Address != (bellatrix.ExecutionAddress{0x02}) {
		t.Errorf("builder withdrawal = %+v, want builder 30, index 11", b)
	}
	if builders[1].BuilderIndex != 0 {
		t.Errorf("builder 0 came out as %d", builders[1].BuilderIndex)
	}
}

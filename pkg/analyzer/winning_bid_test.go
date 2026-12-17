package analyzer

import (
	"math"
	"testing"

	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

// Every proposed Gloas block yields exactly one block-sourced bid row, the
// winner of its slot, and nothing else does: a missed slot has no bid, and a
// pre-Gloas block has none either.
func TestWinningBidRecord(t *testing.T) {
	bid := &gloas.ExecutionPayloadBid{Slot: 11642712, BuilderIndex: 12, Value: 53483840}
	selfBuild := &gloas.ExecutionPayloadBid{Slot: 11642710, BuilderIndex: gloas.BuilderIndex(math.MaxUint64)}

	for name, tc := range map[string]struct {
		block *spec.AgnosticBlock
		want  *gloas.ExecutionPayloadBid
	}{
		"builder block":   {&spec.AgnosticBlock{Slot: 11642712, Proposed: true, PayloadBid: bid}, bid},
		"self-build":      {&spec.AgnosticBlock{Slot: 11642710, Proposed: true, PayloadBid: selfBuild}, selfBuild},
		"missed slot":     {&spec.AgnosticBlock{Slot: 11642711, Proposed: false}, nil},
		"pre-Gloas block": {&spec.AgnosticBlock{Slot: 100, Proposed: true}, nil},
		"nil block":       {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := winningBidRecord(tc.block)
			if tc.want == nil {
				if ok {
					t.Fatalf("got a winning bid row %+v for a block without one", got)
				}
				return
			}
			if !ok {
				t.Fatal("no winning bid row for a proposed Gloas block")
			}
			if got.Source != spec.BidSourceBlock {
				t.Errorf("source = %q, want %q", got.Source, spec.BidSourceBlock)
			}
			if !got.Timestamp.IsZero() {
				t.Errorf("a block row carries arrival time %s, want none", got.Timestamp)
			}
			if got.Bid.Slot != tc.want.Slot || got.Bid.BuilderIndex != tc.want.BuilderIndex ||
				got.Bid.Value != phase0.Gwei(tc.want.Value) {
				t.Errorf("bid = %+v, want %+v", got.Bid, *tc.want)
			}
		})
	}
}

// The block the first block of nextState builds on is settled by nextState,
// and when currentState's whole epoch was missed that block lives in
// prevState. The last block of nextState is left for the next pass.
func TestSettledGloasBlocks(t *testing.T) {
	gloasBlock := func(slot phase0.Slot) *spec.AgnosticBlock {
		return &spec.AgnosticBlock{Slot: slot, Proposed: true, PayloadBid: &gloas.ExecutionPayloadBid{}}
	}
	slots := func(blocks []*spec.AgnosticBlock) []phase0.Slot {
		out := []phase0.Slot{}
		for _, b := range blocks {
			out = append(out, b.Slot)
		}
		return out
	}
	prev := &spec.AgnosticState{Blocks: []*spec.AgnosticBlock{gloasBlock(62), gloasBlock(63)}}
	emptyEpoch := &spec.AgnosticState{Blocks: []*spec.AgnosticBlock{{Slot: 64}, {Slot: 65}}}
	current := &spec.AgnosticState{Blocks: []*spec.AgnosticBlock{gloasBlock(70), {Slot: 95}}}
	next := &spec.AgnosticState{Blocks: []*spec.AgnosticBlock{gloasBlock(96), {Slot: 97}, gloasBlock(98), gloasBlock(127)}}

	for name, tc := range map[string]struct {
		prev, current *spec.AgnosticState
		want          []phase0.Slot
	}{
		"parent in currentState":        {prev, current, []phase0.Slot{70, 96, 98}},
		"currentState epoch all missed": {prev, emptyEpoch, []phase0.Slot{63, 96, 98}},
		"no earlier block at all":       {&spec.AgnosticState{}, emptyEpoch, []phase0.Slot{96, 98}},
	} {
		t.Run(name, func(t *testing.T) {
			got := slots(settledGloasBlocks(tc.prev, tc.current, next))
			if len(got) != len(tc.want) {
				t.Fatalf("settled %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("settled %v, want %v", got, tc.want)
				}
			}
		})
	}
}

package analyzer

import (
	"testing"
	"time"

	eth2spec "github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/bellatrix"
	"github.com/attestantio/go-eth2-client/spec/capella"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

func settleRoot(b byte) phase0.Root { return phase0.Root{b} }

// revealedGloasBlock is a block whose envelope was fetched: 2 transactions and
// a withdrawal that only exist if the chain applied its payload.
func revealedGloasBlock() *spec.AgnosticBlock {
	return &spec.AgnosticBlock{
		Slot:       100,
		Root:       settleRoot(0x10),
		Proposed:   true,
		PayloadBid: &gloas.ExecutionPayloadBid{BlockHash: phase0.Hash32{0xaa}, ParentBlockHash: phase0.Hash32{0x99}},
		ExecutionPayload: spec.AgnosticExecutionPayload{
			BlockHash:    phase0.Hash32{0xaa},
			BlockNumber:  1234,
			Timestamp:    1742214600,
			Transactions: []bellatrix.Transaction{{0x01}, {0x02}},
			Withdrawals:  []*capella.Withdrawal{{Index: 1, ValidatorIndex: 7, Amount: 5}},
		},
		PayloadRevealed: true,
	}
}

// The child's bid tells whether the chain applied the parent's payload, the
// same test process_parent_execution_payload sets the availability bit on.
func TestPayloadAppliedByChild(t *testing.T) {
	parent := revealedGloasBlock()
	childOf := func(parentRoot phase0.Root, parentHash phase0.Hash32) *spec.AgnosticBlock {
		return &spec.AgnosticBlock{
			Slot:       101,
			Root:       settleRoot(0x11),
			ParentRoot: parentRoot,
			Proposed:   true,
			PayloadBid: &gloas.ExecutionPayloadBid{ParentBlockHash: parentHash},
		}
	}

	for name, tc := range map[string]struct {
		block, child   *spec.AgnosticBlock
		applied, known bool
	}{
		"child builds on the payload":     {parent, childOf(parent.Root, phase0.Hash32{0xaa}), true, true},
		"child builds on the grandparent": {parent, childOf(parent.Root, phase0.Hash32{0x99}), false, true},
		"no child yet":                    {parent, nil, false, false},
		"not this block's child":          {parent, childOf(settleRoot(0x42), phase0.Hash32{0xaa}), false, false},
		"pre-Gloas block":                 {&spec.AgnosticBlock{Slot: 100, Root: parent.Root, Proposed: true}, childOf(parent.Root, phase0.Hash32{0xaa}), false, false},
		"missed child slot":               {parent, &spec.AgnosticBlock{Slot: 101, ParentRoot: parent.Root}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			applied, known := payloadAppliedByChild(tc.block, tc.child)
			if applied != tc.applied || known != tc.known {
				t.Errorf("got (applied %v, known %v), want (%v, %v)", applied, known, tc.applied, tc.known)
			}
		})
	}
}

// A revealed payload the chain did not apply is dropped from the cached block,
// so the rewards and any later rewrite see no transactions or withdrawals.
// With block metrics off nothing was written for it, so nothing is written or
// deleted now either: a nil DB client would panic if it were.
func TestSettlePayloadDropsWithoutTouchingTheDBWhenBlockMetricsAreOff(t *testing.T) {
	s := &ChainAnalyzer{}
	block := revealedGloasBlock()

	s.settlePayload(block, false)

	if block.PayloadRevealed {
		t.Error("the payload is still marked revealed")
	}
	if len(block.ExecutionPayload.Transactions) != 0 || len(block.ExecutionPayload.Withdrawals) != 0 {
		t.Errorf("the dropped payload kept %d transactions and %d withdrawals",
			len(block.ExecutionPayload.Transactions), len(block.ExecutionPayload.Withdrawals))
	}
}

// Nothing to do when the download already matches the chain.
func TestSettlePayloadLeavesAMatchingBlockAlone(t *testing.T) {
	s := &ChainAnalyzer{}
	block := revealedGloasBlock()

	s.settlePayload(block, true)

	if !block.PayloadRevealed || len(block.ExecutionPayload.Transactions) != 2 {
		t.Error("a payload the chain applied was changed")
	}
}

// While ProcessBlock holds the slot, the reconciliation must not replace the
// payload it is reading.
func TestSettlePayloadWaitsForTheSlot(t *testing.T) {
	s := &ChainAnalyzer{}
	block := revealedGloasBlock()

	unlock := s.payloadLocks.lock(block.Slot)
	done := make(chan struct{})
	go func() {
		s.settlePayload(block, false)
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("the payload was settled while another holder had the slot")
	case <-time.After(50 * time.Millisecond):
	}
	if !block.PayloadRevealed {
		t.Fatal("the payload was dropped under the slot holder")
	}
	unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("settling did not resume once the slot was released")
	}
	if block.PayloadRevealed {
		t.Error("the payload was not dropped after the slot was released")
	}
}

// The deposit logs of a Gloas payload go when the slot's block no longer
// carries that payload, keyed by the EL block of the payload as it was before
// the drop (DropExecutionPayload zeroes the block number).
func TestDroppedPayloadELBlock(t *testing.T) {
	revealed := revealedGloasBlock()
	dropped := revealedGloasBlock()
	dropped.DropExecutionPayload()
	withheld := revealedGloasBlock()
	withheld.DropExecutionPayload()
	other := revealedGloasBlock()
	other.Root = settleRoot(0x20)
	other.PayloadBid = &gloas.ExecutionPayloadBid{BlockHash: phase0.Hash32{0xbb}}
	other.ExecutionPayload.BlockHash = phase0.Hash32{0xbb}
	preGloas := &spec.AgnosticBlock{Slot: 100, Proposed: true,
		ExecutionPayload: spec.AgnosticExecutionPayload{BlockHash: phase0.Hash32{0xcc}, BlockNumber: 99}}
	missed := &spec.AgnosticBlock{Slot: 100}

	const wantHash = "0xaa00000000000000000000000000000000000000000000000000000000000000"
	for name, tc := range map[string]struct {
		old, current *spec.AgnosticBlock
		ok           bool
	}{
		"payload dropped":           {revealed, dropped, true},
		"block replaced by another": {revealed, other, true},
		"block replaced by a miss":  {revealed, missed, true},
		"payload kept":              {revealed, revealedGloasBlock(), false},
		"payload recovered":         {withheld, revealed, false},
		"pre-Gloas block replaced":  {preGloas, missed, false},
		"nothing was there to drop": {missed, revealed, false},
	} {
		t.Run(name, func(t *testing.T) {
			number, hash, ok := droppedPayloadELBlock(tc.old, tc.current)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if ok && (number != 1234 || hash != wantHash) {
				t.Errorf("EL block = (%d, %s), want (1234, %s)", number, hash, wantHash)
			}
		})
	}
}

// Only a block the state's chain has at its slot is settled: a state
// downloaded during a reorg walk can still point at the orphan of a slot the
// walk had not reached, and the availability bit is about the canonical one.
func TestCanonicalIn(t *testing.T) {
	block := revealedGloasBlock()
	roots := make([]phase0.Root, spec.SlotsPerHistoricalRoot)
	roots[block.Slot] = block.Root
	state := &spec.AgnosticState{BlockRoots: roots}

	if !canonicalIn(state, block) {
		t.Error("the canonical block was not recognised")
	}
	orphan := revealedGloasBlock()
	orphan.Root = settleRoot(0x66)
	if canonicalIn(state, orphan) {
		t.Error("an orphan of the same slot was taken as canonical")
	}
	if canonicalIn(&spec.AgnosticState{}, block) {
		t.Error("a state without block roots vouched for a block")
	}
}

// reconcileGloasPayloads drops the revealed payload of a canonical block whose
// bit is clear, and leaves alone the orphan a reorg-time state still points
// at, whatever the bit says. Block metrics are off, so no DB is needed.
func TestReconcileSettlesOnlyCanonicalBlocks(t *testing.T) {
	for name, canonical := range map[string]bool{"canonical block": true, "orphan": false} {
		t.Run(name, func(t *testing.T) {
			block := revealedGloasBlock()
			child := &spec.AgnosticBlock{Slot: 101, Root: settleRoot(0x11), ParentRoot: block.Root, Proposed: true,
				PayloadBid: &gloas.ExecutionPayloadBid{}}
			roots := make([]phase0.Root, spec.SlotsPerHistoricalRoot)
			roots[100] = settleRoot(0x77) // another block holds slot 100
			if canonical {
				roots[100] = block.Root
			}
			roots[101] = child.Root
			next := &spec.AgnosticState{
				Version:             eth2spec.DataVersionGloas,
				Blocks:              []*spec.AgnosticBlock{block, child},
				BlockRoots:          roots,
				PayloadAvailability: make([]uint8, spec.SlotsPerHistoricalRoot/8), // bit 100 clear
			}

			(&ChainAnalyzer{}).reconcileGloasPayloads(&spec.AgnosticState{}, &spec.AgnosticState{}, next)

			if dropped := !block.PayloadRevealed; dropped != canonical {
				t.Errorf("payload dropped = %v, want %v", dropped, canonical)
			}
		})
	}
}

// The withdrawals a dropped payload left owed are carried by the next revealed
// payload. The search stops at the first slot that carried them and never
// looks past two epochs.
func TestFindCarrierStopsAtTheFirstCarrierWithinTwoEpochs(t *testing.T) {
	var visited []phase0.Slot
	findCarrier(100, func(slot phase0.Slot) bool {
		visited = append(visited, slot)
		return slot == 103
	})
	if len(visited) != 3 || visited[0] != 101 || visited[2] != 103 {
		t.Errorf("visited %v, want [101 102 103]", visited)
	}

	visited = nil
	findCarrier(100, func(slot phase0.Slot) bool {
		visited = append(visited, slot)
		return false
	})
	if n := len(visited); n != 2*spec.SlotsPerEpoch || visited[n-1] != 100+2*spec.SlotsPerEpoch {
		t.Errorf("visited %d slots up to %d, want %d up to %d", n, visited[n-1], 2*spec.SlotsPerEpoch, 100+2*spec.SlotsPerEpoch)
	}
}

func TestCarriesRevealedPayload(t *testing.T) {
	withheld := revealedGloasBlock()
	withheld.DropExecutionPayload()
	for name, tc := range map[string]struct {
		block *spec.AgnosticBlock
		want  bool
	}{
		"revealed Gloas payload": {revealedGloasBlock(), true},
		"withheld or dropped":    {withheld, false},
		"missed slot":            {&spec.AgnosticBlock{Slot: 101}, false},
		"pre-Gloas block":        {&spec.AgnosticBlock{Slot: 101, Proposed: true}, false},
		"not cached":             {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := carriesRevealedPayload(tc.block); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// The top block of a reorg walk has no child. A late envelope the node serves
// now must not bring back a payload that the earlier download, or the
// reconciliation, left out: the status known for the same block stands.
func TestReorgPayloadStatus(t *testing.T) {
	withheld := revealedGloasBlock()
	withheld.DropExecutionPayload()
	served := revealedGloasBlock() // the walk re-downloaded it with the late envelope
	other := revealedGloasBlock()
	other.Root = settleRoot(0x20)
	fetchFailed := revealedGloasBlock()
	fetchFailed.DropExecutionPayload()
	fetchFailed.PayloadFetchFailed = true
	child := &spec.AgnosticBlock{Slot: 101, Root: settleRoot(0x11), ParentRoot: served.Root, Proposed: true,
		PayloadBid: &gloas.ExecutionPayloadBid{ParentBlockHash: phase0.Hash32{0x99}}} // EMPTY parent

	for name, tc := range map[string]struct {
		old, new, child *spec.AgnosticBlock
		applied, known  bool
	}{
		"child decides":                      {served, served, child, false, true},
		"top block keeps its known status":   {withheld, served, nil, false, true},
		"top block, revealed both times":     {revealedGloasBlock(), served, nil, true, true},
		"top block replaced by another one":  {withheld, other, nil, false, false},
		"top block whose first fetch failed": {fetchFailed, served, nil, false, false},
		"top block was a missed slot":        {&spec.AgnosticBlock{Slot: 100, Root: served.Root}, served, nil, false, false},
		"pre-Gloas top block":                {&spec.AgnosticBlock{Slot: 100, Root: served.Root, Proposed: true}, &spec.AgnosticBlock{Slot: 100, Root: served.Root, Proposed: true}, nil, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			applied, known := reorgPayloadStatus(tc.old, tc.new, tc.child)
			if applied != tc.applied || known != tc.known {
				t.Errorf("got (applied %v, known %v), want (%v, %v)", applied, known, tc.applied, tc.known)
			}
		})
	}
}

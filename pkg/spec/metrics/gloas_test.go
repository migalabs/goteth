package metrics

import (
	"testing"

	ethspec "github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/capella"
	"github.com/attestantio/go-eth2-client/spec/electra"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	local_spec "github.com/migalabs/goteth/pkg/spec"
)

// Gloas (EIP-8061) splits the churn: deposits consume an activation-only churn
// of max(128 ETH, TAB/32768) capped at 256 ETH, and consolidations get their
// own TAB/65536. Values below are worked out by hand from the spec (unchanged from beta.2 to beta.6).
func TestGloasChurnLimits(t *testing.T) {
	cases := []struct {
		name          string
		tab           phase0.Gwei
		activation    uint64
		consolidation uint64
	}{
		// 1M ETH: TAB/32768 = 30.5 ETH, floored at 128 ETH. TAB/65536 = 15.25 ETH -> 15 ETH.
		{"floor", 1_000_000_000_000_000, 128_000_000_000, 15_000_000_000},
		// 6M ETH: TAB/32768 = 183.1 ETH -> 183 ETH. TAB/65536 = 91.5 ETH -> 91 ETH.
		{"between", 6_000_000_000_000_000, 183_000_000_000, 91_000_000_000},
		// 34M ETH: TAB/32768 = 1037.5 ETH, capped at 256 ETH. TAB/65536 = 518.7 ETH -> 518 ETH.
		{"cap", 34_000_000_000_000_000, 256_000_000_000, 518_000_000_000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := &local_spec.AgnosticState{Version: ethspec.DataVersionGloas, TotalActiveBalance: c.tab}
			if got := depositChurnLimit(state); got != c.activation {
				t.Errorf("deposit churn = %d, want %d", got, c.activation)
			}
			if got := consolidationChurnLimit(state); got != c.consolidation {
				t.Errorf("consolidation churn = %d, want %d", got, c.consolidation)
			}
		})
	}
}

// Before Gloas the dispatchers must keep returning the Electra values.
func TestPreGloasChurnUnchanged(t *testing.T) {
	for _, v := range []ethspec.DataVersion{ethspec.DataVersionElectra, ethspec.DataVersionFulu} {
		state := &local_spec.AgnosticState{Version: v, TotalActiveBalance: 34_000_000_000_000_000}
		if got, want := depositChurnLimit(state), getActivationExitChurnLimit(state); got != want {
			t.Errorf("%s deposit churn = %d, want %d", v, got, want)
		}
		if got, want := consolidationChurnLimit(state), getConsolidationChurnLimit(state); got != want {
			t.Errorf("%s consolidation churn = %d, want %d", v, got, want)
		}
	}
}

// payloadMatches fixture: a parent block P at slot 99 and the including block
// B at slot 100. The attestation votes for P at slot 99.
func gloasPayloadFixture(parentFull bool) (ElectraMetrics, *local_spec.AgnosticBlock) {
	parentHash := phase0.Hash32{0xaa}
	parent := &local_spec.AgnosticBlock{
		Slot:       99,
		Root:       root(0x99),
		Proposed:   true,
		PayloadBid: &gloas.ExecutionPayloadBid{BlockHash: parentHash},
	}
	childParentHash := phase0.Hash32{0xbb} // builds on an older payload: parent EMPTY
	if parentFull {
		childParentHash = parentHash
	}
	child := &local_spec.AgnosticBlock{
		Slot:       100,
		Root:       root(0x100 % 256),
		ParentRoot: parent.Root,
		Proposed:   true,
		PayloadBid: &gloas.ExecutionPayloadBid{ParentBlockHash: childParentHash},
	}
	blockRoots := make([]phase0.Root, local_spec.SlotsPerHistoricalRoot)
	blockRoots[98] = root(0x98)
	blockRoots[99] = parent.Root
	availability := make([]uint8, local_spec.SlotsPerHistoricalRoot/8)
	if parentFull {
		availability[99/8] |= 1 << (99 % 8)
	}
	next := &local_spec.AgnosticState{BlockRoots: blockRoots, Blocks: []*local_spec.AgnosticBlock{parent, child}, PayloadAvailability: availability}
	m := ElectraMetrics{}
	m.baseMetrics.NextState = next
	m.baseMetrics.CurrentState = &local_spec.AgnosticState{}
	m.baseMetrics.PrevState = &local_spec.AgnosticState{}
	return m, child
}

func gloasAttestation(slot phase0.Slot, head phase0.Root, index phase0.CommitteeIndex) electra.Attestation {
	return electra.Attestation{Data: &phase0.AttestationData{Slot: slot, Index: index, BeaconBlockRoot: head}}
}

func TestGloasPayloadMatches(t *testing.T) {
	cases := []struct {
		name       string
		parentFull bool
		attSlot    phase0.Slot
		index      phase0.CommitteeIndex
		want       bool
	}{
		// Same-slot vote (slot 99 holds P, slot 98 does not): always matches.
		{"same slot", false, 99, 0, true},
		// Vote at a later slot pointing at P (slot 100 has no new root in the
		// state, so it is not same-slot): index must equal parent availability.
		// Slot 100 was missed, so its own bit is clear: these cases also pin
		// that the bit is read at parent_slot (99), not at data.slot.
		{"full parent index 1", true, 100, 1, true},
		{"full parent index 0", true, 100, 0, false},
		{"empty parent index 0", false, 100, 0, true},
		{"empty parent index 1", false, 100, 1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, child := gloasPayloadFixture(c.parentFull)
			// slot 100 root in the state still points at P (a skipped slot view)
			m.baseMetrics.NextState.BlockRoots[100] = root(0x99)
			att := gloasAttestation(c.attSlot, root(0x99), c.index)
			if got := m.payloadMatches(att, *child); got != c.want {
				t.Errorf("payloadMatches = %v, want %v", got, c.want)
			}
		})
	}
}

// Pre-Gloas blocks carry no bid, so the payload constraint never applies.
func TestPayloadMatchesPreGloas(t *testing.T) {
	m, _ := gloasPayloadFixture(false)
	att := gloasAttestation(100, root(0x99), 0)
	if !m.payloadMatches(att, local_spec.AgnosticBlock{Slot: 100}) {
		t.Error("pre-Gloas block must not apply the payload constraint")
	}
}

// The payload index comes from the availability bit of the parent slot, so a
// bid hash that disagrees with the state must not win.
func TestGloasPayloadMatchesReadsTheState(t *testing.T) {
	m, child := gloasPayloadFixture(false)
	child.PayloadBid.ParentBlockHash = phase0.Hash32{0xaa} // bid claims FULL, state says EMPTY
	m.baseMetrics.NextState.BlockRoots[100] = root(0x99)
	if m.payloadMatches(gloasAttestation(100, root(0x99), 1), *child) {
		t.Error("index 1 matched although the state marks the parent payload as not applied")
	}
}

// applyGloasWithdrawals worked example. Validators 0..2. currentState ends with
// pew = W(D0) = {v0: 5}. In nextState's epoch:
//
//	slot 200 block A, parent = last block of currentState (FULL): A deducts W(A)
//	slot 201 block B, parent A EMPTY (A's envelope was revealed late and orphaned)
//	slot 202 block C, parent B FULL: C deducts W(C)
//	nextState pew = W(C) = {v2: 9}
//
// The parent payloads applied are: currentState's last (carrying W(D0)) at A
// and B's (carrying W(A), owed since A, since B did not deduct) at C. A's own
// orphaned envelope also carried W(A) and must not be counted again.
// Deducted = W(A) + W(C) = {v1: 7, v2: 9}.
func TestApplyGloasWithdrawals(t *testing.T) {
	ws := func(pairs ...uint64) []*capella.Withdrawal {
		out := []*capella.Withdrawal{}
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, &capella.Withdrawal{ValidatorIndex: phase0.ValidatorIndex(pairs[i]), Amount: phase0.Gwei(pairs[i+1])})
		}
		return out
	}
	gloasBlock := func(slot phase0.Slot, revealed bool, wds []*capella.Withdrawal) *local_spec.AgnosticBlock {
		return &local_spec.AgnosticBlock{
			Slot: slot, Proposed: true, PayloadRevealed: revealed,
			PayloadBid:       &gloas.ExecutionPayloadBid{},
			ExecutionPayload: local_spec.AgnosticExecutionPayload{Withdrawals: wds},
		}
	}
	builder := &capella.Withdrawal{ValidatorIndex: phase0.ValidatorIndex(local_spec.BuilderIndexFlag | 1), Amount: 1_000}

	last := gloasBlock(199, true, ws(0, 5))
	a := gloasBlock(200, true, ws(1, 7)) // orphaned envelope, still held
	b := gloasBlock(201, true, append(ws(1, 7), builder))
	c := gloasBlock(202, true, ws(2, 9))

	availability := make([]uint8, local_spec.SlotsPerHistoricalRoot/8)
	setBit := func(slot int) { availability[slot/8] |= 1 << (slot % 8) }
	setBit(199) // parent of A applied
	setBit(201) // parent of C applied (A at 200 was not)

	current := &local_spec.AgnosticState{
		Version: ethspec.DataVersionGloas, Blocks: []*local_spec.AgnosticBlock{last},
		PayloadExpectedWithdrawals: ws(0, 5),
	}
	next := &local_spec.AgnosticState{
		Version: ethspec.DataVersionGloas, Validators: make([]*phase0.Validator, 3),
		Blocks:              []*local_spec.AgnosticBlock{a, b, c},
		PayloadAvailability: availability, PayloadExpectedWithdrawals: ws(2, 9),
	}
	applyGloasWithdrawals(nil, current, next)

	want := []phase0.Gwei{0, 7, 9}
	for v, w := range want {
		if next.Withdrawals[v] != w {
			t.Errorf("validator %d: deducted %d, want %d", v, next.Withdrawals[v], w)
		}
	}
	if next.TotalWithdrawalsAmount != 16 || next.WithdrawalsNum != 2 {
		t.Errorf("totals = %d gwei / %d entries, want 16 / 2", next.TotalWithdrawalsAmount, next.WithdrawalsNum)
	}
}

// At the fork the first Gloas block's parent is a Fulu block whose withdrawals
// Fulu already deducted, and the upgraded state owes nothing yet.
func TestApplyGloasWithdrawalsAtTheFork(t *testing.T) {
	fulu := &local_spec.AgnosticBlock{Slot: 99, Proposed: true, ExecutionPayload: local_spec.AgnosticExecutionPayload{
		Withdrawals: []*capella.Withdrawal{{ValidatorIndex: 0, Amount: 50}}}}
	first := &local_spec.AgnosticBlock{Slot: 100, Proposed: true, PayloadRevealed: true, PayloadBid: &gloas.ExecutionPayloadBid{}}
	availability := make([]uint8, local_spec.SlotsPerHistoricalRoot/8)
	for i := range availability {
		availability[i] = 0xff // upgrade_to_gloas marks every slot available
	}
	current := &local_spec.AgnosticState{Version: ethspec.DataVersionFulu, Blocks: []*local_spec.AgnosticBlock{fulu}}
	next := &local_spec.AgnosticState{
		Version: ethspec.DataVersionGloas, Validators: make([]*phase0.Validator, 2),
		Blocks: []*local_spec.AgnosticBlock{first}, PayloadAvailability: availability,
		PayloadExpectedWithdrawals: []*capella.Withdrawal{{ValidatorIndex: 1, Amount: 3}},
	}
	applyGloasWithdrawals(nil, current, next)
	if next.Withdrawals[0] != 0 || next.Withdrawals[1] != 3 {
		t.Errorf("deducted %v, want [0 3]", next.Withdrawals)
	}
}

func root(b byte) phase0.Root {
	var r phase0.Root
	r[0] = b
	return r
}

// When currentState's whole epoch was missed, the first block of nextState
// builds on prevState's last block: its applied payload still has to be
// counted, or the telescoping sum goes negative and the withdrawals it
// carried vanish from the rewards.
func TestApplyGloasWithdrawalsAfterAnEmptyEpoch(t *testing.T) {
	ws := func(v phase0.ValidatorIndex, amount phase0.Gwei) []*capella.Withdrawal {
		return []*capella.Withdrawal{{ValidatorIndex: v, Amount: amount}}
	}
	lastOfPrev := &local_spec.AgnosticBlock{
		Slot: 63, Proposed: true, PayloadRevealed: true,
		PayloadBid:       &gloas.ExecutionPayloadBid{},
		ExecutionPayload: local_spec.AgnosticExecutionPayload{Withdrawals: ws(0, 5)},
	}
	missed := &local_spec.AgnosticBlock{Slot: 64}
	first := &local_spec.AgnosticBlock{Slot: 96, Proposed: true, PayloadRevealed: true, PayloadBid: &gloas.ExecutionPayloadBid{}}

	availability := make([]uint8, local_spec.SlotsPerHistoricalRoot/8)
	availability[63/8] |= 1 << (63 % 8)

	prev := &local_spec.AgnosticState{Version: ethspec.DataVersionGloas, Blocks: []*local_spec.AgnosticBlock{lastOfPrev}}
	current := &local_spec.AgnosticState{
		Version: ethspec.DataVersionGloas, Blocks: []*local_spec.AgnosticBlock{missed},
		PayloadExpectedWithdrawals: ws(0, 5), // W(63), still owed through the empty epoch
	}
	next := &local_spec.AgnosticState{
		Version: ethspec.DataVersionGloas, Validators: make([]*phase0.Validator, 2),
		Blocks: []*local_spec.AgnosticBlock{first}, PayloadAvailability: availability,
		PayloadExpectedWithdrawals: append(ws(0, 4), ws(1, 3)...), // W(96)
	}
	applyGloasWithdrawals(prev, current, next)
	// Deducted in the window = W(96). Without prevState's block, validator 0
	// would read -5+4 and be dropped as negative.
	if next.Withdrawals[0] != 4 || next.Withdrawals[1] != 3 {
		t.Errorf("deducted %v, want [4 3]", next.Withdrawals)
	}
	if next.WithdrawalsNum != 2 || next.TotalWithdrawalsAmount != 7 {
		t.Errorf("totals = %d entries / %d gwei, want 2 / 7", next.WithdrawalsNum, next.TotalWithdrawalsAmount)
	}
}

package analyzer

import (
	"fmt"
	"sort"

	v1 "github.com/attestantio/go-eth2-client/api/v1"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

func (s *ChainAnalyzer) AdvanceFinalized(newFinalizedSlot phase0.Slot) {

	// Each FinalizedCheckpointEvent fires a new `go AdvanceFinalized(...)`. If a
	// previous invocation is still running, two goroutines race over the same
	// StateHistory: the new one calls CleanUpTo and evicts entries that the old
	// one is still blocked on inside StateHistory.Wait/BlockHistory.Wait, which
	// then deadlocks holding processerBook slots until the whole pool is leaked.
	// Skip overlapping invocations — the next finalized event will pick up any
	// epochs the skipped one would have processed (the iteration is monotonic
	// over GetKeyList()).
	if !s.advanceFinalizedMu.TryLock() {
		log.Infof("AdvanceFinalized already in progress, skipping invocation for slot %d", newFinalizedSlot)
		return
	}
	defer s.advanceFinalizedMu.Unlock()

	finalizedEpoch := newFinalizedSlot / spec.SlotsPerEpoch

	stateKeys := s.downloadCache.StateHistory.GetKeyList()

	stateKeys = epochsToVisit(stateKeys, s.pendingReprocess, s.downloadCache.StateHistory.Available)

	// Sort keys so we process epochs in ascending order. This guarantees
	// that when we reach epoch E, we already know whether blocks in
	// earlier epochs (E-1, E-2) changed and can propagate reprocessing.
	sort.Slice(stateKeys, func(i, j int) bool { return stateKeys[i] < stateKeys[j] })

	advance := false
	epochsWithChangedBlocks := make(map[uint64]bool)
	// Epochs whose state object this invocation replaced, by re-download or by
	// refreshing its blocks. The rows derived from those states are what goes
	// stale, so this, not epochsWithChangedBlocks, is what gets carried.
	epochsWithChangedState := make(map[uint64]bool)

	for _, epoch := range stateKeys {
		if epoch >= uint64(finalizedEpoch) {
			continue // only process epochs that are before the given epoch
		}
		advance = true // only set flag if there is something to do

		// Re-added from the carried set above and evicted since. Both the
		// block loop and the state root check below Wait on entries that are
		// no longer in the cache, so they have to be back before either runs.
		if !s.downloadCache.StateHistory.Available(epoch) {
			s.ensureDependencyStates(epoch)

			// DownloadState adds the state inline, so still missing here means
			// it could not be fetched. Falling through would Wait on it
			// forever while holding advanceFinalizedMu, which stops every
			// later invocation too - the failure mode this loop already
			// documents elsewhere. Count the attempt and move on.
			if !s.downloadCache.StateHistory.Available(epoch) {
				log.Errorf("carried epoch %d could not be restored to the cache; skipping it this pass", epoch)
				s.settleReprocess(epoch, false)
				continue
			}
		}

		// --- Step 1: verify block roots FIRST ---
		// Blocks must be checked before state metrics are (re)processed,
		// because state processing reads block data (e.g. isFlagPossible
		// uses prevState.Blocks to decide the head attester reward).
		blocksChanged := false
		for slot := (epoch * spec.SlotsPerEpoch); slot < ((epoch + 1) * spec.SlotsPerEpoch); slot++ {

			cacheBlock, err := s.downloadCache.BlockHistory.Wait(s.ctx, slot)
			if err != nil {
				log.Errorf("context cancelled waiting for block at slot %d: %s", slot, err)
				return
			}
			finalizedBlockRoot := s.cli.RequestBlockRoot(phase0.Slot(cacheBlock.Slot))
			cacheBlockRoot := cacheBlock.Root

			if finalizedBlockRoot != cacheBlockRoot {
				log.Warnf("cache block root: %s\nfinalized block root: %s", cacheBlockRoot, finalizedBlockRoot)
				log.Warnf("block root for block (slot=%d) incorrect, redownload", cacheBlock.Slot)

				unlockOld := s.payloadLocks.lock(phase0.Slot(slot))
				oldBlock := *cacheBlock
				unlockOld()
				s.DownloadBlock(phase0.Slot(slot))
				newBlock, err := s.downloadCache.BlockHistory.Wait(s.ctx, slot)
				if err != nil {
					log.Errorf("context cancelled waiting for block at slot %d: %s", slot, err)
					return
				}
				s.deletePayloadRows(&oldBlock, newBlock)
				log.Infof("rewriting metrics for slot %d", slot)
				s.ProcessBlock(phase0.Slot(slot))
				blocksChanged = true
			}
		}

		if blocksChanged {
			epochsWithChangedBlocks[epoch] = true
			// Refreshing the blocks below rewrites the derived fields of state
			// epoch, so record it here rather than after the state root check:
			// that check can fail and skip the rest of this iteration.
			epochsWithChangedState[epoch] = true
			// Refresh the state's Blocks array so it points to the newly
			// downloaded block objects instead of the stale pre-reorg ones.
			if err := s.downloadCache.RefreshStateBlocks(s.ctx, epoch); err != nil {
				// The state still points at the pre-reorg blocks, so anything
				// derived from it now would be built on the orphaned chain.
				// Carry it rather than rewrite it: the old rows stay, which is
				// wrong, but the retry can replace them with correct ones,
				// whereas rewriting now records the wrong values as final.
				log.Errorf("failed to refresh state blocks for epoch %d: %s", epoch, err)
				s.settleReprocess(epoch, false)
				continue
			}
		}

		// --- Step 2: verify state root ---
		cacheState, err := s.downloadCache.StateHistory.Wait(s.ctx, epoch)
		if err != nil {
			log.Errorf("context cancelled waiting for state at epoch %d: %s", epoch, err)
			return
		}
		finalizedStateRoot, err := s.cli.RequestStateRoot(phase0.Slot(cacheState.Slot))
		if err != nil {
			log.Errorf("could not get state root at slot %d: %s", cacheState.Slot, err)
			// This epoch is unresolved: its state may be stale and nothing here
			// can tell. Rewriting anyway would derive the rows from what may
			// still be the pre-reorg copy, so carry it instead. The loop can
			// revisit an evicted epoch now, which is what makes a debt below
			// the finalized boundary payable at all.
			s.settleReprocess(epoch, false)
			continue
		}

		stateRootChanged := finalizedStateRoot != cacheState.StateRoot

		// Determine if state metrics need reprocessing.
		// ProcessStateTransitionMetrics(E) uses three states:
		//   prevState  (E-2) — validator rewards via isFlagPossible
		//   currentState (E-1) — block rewards
		//   nextState  (E)   — proposer duties, epoch metrics
		// If blocks changed in any of those epochs, the derived metrics
		// for epoch E are stale and must be recomputed.
		if stateRootChanged {
			epochsWithChangedState[epoch] = true
		}

		needsReprocess := stateRootChanged || blocksChanged
		if epoch >= 1 && epochsWithChangedBlocks[epoch-1] {
			needsReprocess = true
		}
		if epoch >= 2 && epochsWithChangedBlocks[epoch-2] {
			needsReprocess = true
		}
		if s.carriedEpoch(epoch) {
			needsReprocess = true
		}

		if needsReprocess {
			if stateRootChanged {
				log.Warnf("cache state root: %s\nfinalized state root: %s", cacheState.StateRoot, finalizedStateRoot)
				log.Warnf("state root for state (slot=%d) incorrect, redownloading", cacheState.Slot)

				// Evict the stale state from the in-memory cache and
				// re-download from the beacon node (now finalized).
				// Without this, StateHistory.Wait() returns the same
				// wrong state and the analyzer loops forever.
				stateSlot := phase0.Slot(cacheState.Slot)
				s.downloadCache.StateHistory.Delete(epoch)
				s.DownloadState(stateSlot)
			}

			// ProcessStateTransitionMetrics(E) calls StateHistory.Wait for
			// epochs E, E-1 and E-2. Those dependency states may have been
			// evicted by a previous CleanUpTo call, which would cause Wait
			// to block forever. Re-download any that are missing. (#245)
			s.ensureDependencyStates(epoch)

			s.dbClient.DeleteStateMetrics(phase0.Epoch(epoch))
			log.Infof("rewriting metrics for epoch %d (stateRootChanged=%t, blocksChanged=%t, dep=%t)",
				epoch, stateRootChanged, blocksChanged,
				(epoch >= 1 && epochsWithChangedBlocks[epoch-1]) || (epoch >= 2 && epochsWithChangedBlocks[epoch-2]))
			wrote := s.ProcessStateTransitionMetrics(phase0.Epoch(epoch))
			// The epoch row and proposer duties were deleted just above (the
			// validator rewards are replaced in place, not deleted). If nothing
			// replaced them the epoch is a hole, and the debt is what gets it
			// rewritten later.
			// Settling only here is the point: clearing it on the way in threw
			// the debt away before knowing whether it had been paid (#291).
			s.settleReprocess(epoch, wrote)
		}
	}

	s.carryStaleDependents(epochsWithChangedState, uint64(finalizedEpoch))

	s.downloadCache.CleanUpTo(newFinalizedSlot)

	if advance {
		log.Infof("checked states until slot %d, epoch %d", newFinalizedSlot, newFinalizedSlot/spec.SlotsPerEpoch)
	}
}

// epochsToVisit returns the epochs an invocation should examine: everything
// still in the cache, plus any carried debt whose state has been evicted since
// it was recorded.
//
// Without the second half a debt below the finalized boundary could never be
// paid: CleanUpTo evicts those states at the end of the invocation that
// recorded them, so they are absent from GetKeyList on every later pass and the
// loop never visits them again (migalabs/goteth#291).
func epochsToVisit(cached []uint64, pending map[uint64]bool, available func(uint64) bool) []uint64 {
	visit := cached
	for epoch := range pending {
		if !available(epoch) {
			visit = append(visit, epoch)
		}
	}
	return visit
}

// maxReprocessAttempts bounds the retry. A debt still unpaid after this many
// finalized events is not going to be paid by trying again - most often the
// beacon node no longer serves that state - and an unbounded debt would
// re-download and re-delete the same epoch on every finalized event for the
// life of the process.
const maxReprocessAttempts = 3

// carriedEpoch reports whether this epoch is owed a reprocess. It does not
// clear the debt: settleReprocess does that, and only once something is known
// to have been written. Clearing it here meant an epoch whose rewrite wrote
// nothing had its rows deleted and its debt forgotten in the same pass (#291).
func (s *ChainAnalyzer) carriedEpoch(epoch uint64) bool {
	if !s.pendingReprocess[epoch] {
		return false
	}
	log.Infof("reprocessing epoch %d carried over from an earlier AdvanceFinalized", epoch)
	return true
}

// settleReprocess records the outcome of an attempt to rewrite an epoch.
//
// A successful write clears the debt. A failure keeps it so a later invocation
// retries, up to maxReprocessAttempts, after which the epoch is abandoned with
// an error: its rows are missing, which is at least detectable, and repeating
// the attempt forever would not make them appear.
func (s *ChainAnalyzer) settleReprocess(epoch uint64, wrote bool) {
	if s.pendingReprocess == nil {
		s.pendingReprocess = make(map[uint64]bool)
	}
	if s.reprocessAttempts == nil {
		s.reprocessAttempts = make(map[uint64]int)
	}

	if wrote {
		delete(s.pendingReprocess, epoch)
		delete(s.reprocessAttempts, epoch)
		return
	}

	s.reprocessAttempts[epoch]++
	attempts := s.reprocessAttempts[epoch]
	if attempts >= maxReprocessAttempts {
		delete(s.pendingReprocess, epoch)
		delete(s.reprocessAttempts, epoch)
		log.Errorf("epoch %d could not be reprocessed after %d attempts; its derived rows are missing or stale and nothing further will retry them",
			epoch, maxReprocessAttempts)
		return
	}

	s.pendingReprocess[epoch] = true
	log.Warnf("epoch %d could not be reprocessed (attempt %d of %d); carrying it to the next finalized event",
		epoch, attempts, maxReprocessAttempts)
}

// carryStaleDependents records the epochs whose derived rows this invocation
// made stale but could not rewrite itself.
//
// Replacing the state at epoch E leaves rows belonging to later epochs stale:
// the epoch row for E is written by processing E+1 (ExportToEpoch reads
// CurrentState), and the validator rewards for E+1 and E+2 by processing E+1
// and E+2, both of which read state E. AdvanceFinalized reprocesses those when
// its loop reaches them, but it skips everything at or past the finalized
// boundary, and the flags that would have marked them do not survive the call,
// so the next invocation no longer knows they are stale. Carrying them is what
// makes a later invocation rewrite them (#285).
//
// The caller passes the epochs whose state object it replaced, whether by
// re-downloading it after a state root mismatch or by refreshing its blocks.
// Both rewrite state E, and it is state E the stale rows derive from. Epochs
// reprocessed only because a predecessor changed do not belong here: their own
// state is untouched, so nothing downstream of them went stale.
//
// Only dependents at or past the boundary are carried, because the loop already
// reached the ones below it in this same invocation and carrying them would
// repeat work.
//
// This used to have a second reason: a debt below the boundary was unpayable,
// since CleanUpTo evicts those states and the loop only iterated what was still
// cached. That no longer holds - epochsToVisit re-adds an evicted debt and
// ensureDependencyStates re-downloads it - so the boundary is now about
// avoiding duplicate work rather than about what can be paid at all.
//
// Callers must hold advanceFinalizedMu.
func (s *ChainAnalyzer) carryStaleDependents(changed map[uint64]bool, finalizedEpoch uint64) {
	if s.pendingReprocess == nil {
		s.pendingReprocess = make(map[uint64]bool)
	}
	for epoch := range changed {
		for _, dependent := range []uint64{epoch + 1, epoch + 2} {
			if dependent >= finalizedEpoch {
				s.pendingReprocess[dependent] = true
			}
		}
	}
}

// ensureDependencyStates checks that the states required by
// ProcessStateTransitionMetrics (epoch, epoch-1, epoch-2) are present in the
// in-memory cache. Any missing state is re-downloaded from the beacon node,
// along with its epoch's blocks (needed by AddNewState).
func (s *ChainAnalyzer) ensureDependencyStates(epoch uint64) {
	depEpochs := []uint64{epoch}
	if epoch >= 1 {
		depEpochs = append(depEpochs, epoch-1)
	}
	if epoch >= 2 {
		depEpochs = append(depEpochs, epoch-2)
	}

	initEpoch := uint64(s.initSlot / spec.SlotsPerEpoch)
	for _, dep := range depEpochs {
		if dep < initEpoch {
			continue
		}
		if s.downloadCache.StateHistory.Available(dep) {
			continue
		}
		log.Infof("dependency state for epoch %d missing from cache, re-downloading", dep)
		// Ensure blocks exist first — AddNewState calls BlockHistory.Wait
		// for every slot in the epoch.
		for slot := dep * spec.SlotsPerEpoch; slot < (dep+1)*spec.SlotsPerEpoch; slot++ {
			if !s.downloadCache.BlockHistory.Available(slot) {
				s.DownloadBlock(phase0.Slot(slot))
			}
		}
		depSlot := phase0.Slot((dep+1)*spec.SlotsPerEpoch - 1)
		s.DownloadState(depSlot)
	}
}

// slotBarrierKey and epochBarrierKey build the processerBook keys HandleReorg
// waits on before replacing what a processor may still be reading.
//
// Both take a slot, because HandleReorg walks slots, and the conversion for the
// epoch one belongs here rather than at the call site. Leaving it to the caller
// is exactly how it went wrong: the epoch barrier was built from the raw slot,
// so it asked for "epoch=15096543" while the processor had registered
// "epoch=471766". No such key is ever in the book, so that wait returned
// immediately every time it ran and the state was replaced underneath a live
// reader (migalabs/goteth#292).
func slotBarrierKey(slot phase0.Slot) string {
	return fmt.Sprintf("%s%d", slotProcesserTag, uint64(slot))
}

func epochBarrierKey(slot phase0.Slot) string {
	return fmt.Sprintf("%s%d", epochProcesserTag, uint64(slot)/spec.SlotsPerEpoch)
}

func (s *ChainAnalyzer) HandleReorg(newReorg v1.ChainReorgEvent) {
	// Each reorg event fires its own goroutine, and two arriving close together
	// walk overlapping slot ranges. Both then call
	// ProcessStateTransitionMetrics for the same epoch, which takes two
	// processerBook tokens for one key and, before #292, returned only one.
	//
	// Serialized rather than skipped, which is where this differs from
	// AdvanceFinalized: that one is monotonic, so an invocation it drops is
	// covered by the next finalized event. A dropped reorg is not covered by
	// anything - nothing else rewrites those slots - so the second walk waits
	// and then runs against the state the first one left.
	s.handleReorgMu.Lock()
	defer s.handleReorgMu.Unlock()

	depth := newReorg.Depth
	reorgSlot := newReorg.Slot

	reorgedSlots := uint64(0)

	cacheHeadBlock := s.downloadCache.GetHeadBlock()
	i := cacheHeadBlock.Slot

	// Epochs whose state the reorg replaced, collected here and rewritten after
	// the walk. See rewriteStateMetrics for why not during it.
	replaced := make([]phase0.Epoch, 0)

	// The next proposed block above the slot being walked, as this walk
	// re-downloaded it. The walk runs downwards, so it is already the new
	// chain's block, and it says whether the chain applied the payload below.
	var child *spec.AgnosticBlock

	for reorgedSlots <= depth { // for every slot in the reorg

		block, err := s.downloadCache.BlockHistory.Wait(s.ctx, SlotTo[uint64](i)) // first check that it was already in the cache
		if err != nil {
			log.Errorf("context cancelled waiting for block at slot %d: %s", i, err)
			return
		}
		if i < reorgSlot && block.Proposed {
			reorgedSlots += 1 // only count as reorged slot if there was a block porposed and we are not at the reorg slot
		}
		s.processerBook.WaitUntilInactive(slotBarrierKey(i)) // wait until has been processed
		// Under the slot lock: the Gloas reconciliation may be replacing this
		// block's payload, and it holds no processerBook key to wait on.
		unlockOld := s.payloadLocks.lock(i)
		oldBlock := *block
		unlockOld()

		s.DownloadBlock(i) // -> inserts into the queue and replaces old block
		newBlock, err := s.downloadCache.BlockHistory.Wait(s.ctx, SlotTo[uint64](i))
		if err != nil {
			log.Errorf("context cancelled waiting for block at slot %d: %s", i, err)
			return
		}

		// Gloas: whether the node serves the envelope is not whether the chain
		// applied the payload (a late reveal is served but not applied, and
		// reconcileGloasPayloads may already have dropped it). The child's bid
		// says which, as it does for execution_payload_availability. With no
		// child yet (the head), the payload stays as downloaded until the
		// epoch's reconciliation settles it.
		if newBlock.Proposed {
			if applied, known := payloadAppliedByChild(newBlock, child); known {
				unlock := s.payloadLocks.lock(i)
				s.alignPayload(newBlock, applied)
				unlock()
			}
			child = newBlock
		}

		// Rewrite when the block changed, or when only its Gloas payload did:
		// the chain applying (or not) a payload changes the slot's EL rows
		// under the same beacon block root.
		rootChanged := newBlock.Root != oldBlock.Root
		if rootChanged || newBlock.PayloadRevealed != oldBlock.PayloadRevealed {
			if rootChanged && block.Proposed { // keep orphans -> if previous block was proposed and roots have changed
				s.dbClient.PersistOrphans([]spec.AgnosticBlock{oldBlock})
			}
			s.deletePayloadRows(&oldBlock, newBlock)
			log.Infof("rewriting metrics for slot %d", i)
			// write slot metrics
			s.ProcessBlock(i)
		} else {
			log.Infof("reorg slot %d: block roots are the same", i)
		}

		if (i+1)%spec.SlotsPerEpoch == 0 { // then we are at the end of the epoch, rewrite state
			epoch := phase0.Epoch(i / spec.SlotsPerEpoch)

			state, err := s.downloadCache.StateHistory.Wait(s.ctx, EpochTo[uint64](epoch)) // first check that it was already in the cache
			if err != nil {
				log.Errorf("context cancelled waiting for state at epoch %d: %s", epoch, err)
				return
			}
			s.processerBook.WaitUntilInactive(epochBarrierKey(i))
			oldState := *state
			s.DownloadState(i) // -> inserts into the queue and replaces old block
			newState, err := s.downloadCache.StateHistory.Wait(s.ctx, EpochTo[uint64](epoch))
			if err != nil {
				log.Errorf("context cancelled waiting for state at epoch %d: %s", epoch, err)
				return
			}

			// Only note it here. Rewriting the metrics now would read the two
			// preceding states, which sit at lower slots this walk has not
			// reached yet and so are still the pre-reorg copies.
			if newState.StateRoot != oldState.StateRoot {
				replaced = append(replaced, epoch)
			}
		}
		i -= 1
	}

	s.rewriteStateMetrics(replaced)
}

// rewriteStateMetrics rewrites the epoch metrics for every state the reorg
// replaced, once every replacement has been downloaded and in ascending epoch
// order.
//
// Both conditions matter, for different reasons.
//
// The walk above runs backwards, so it reaches a higher epoch before the lower
// ones it derives from. ProcessStateTransitionMetrics(E) reads the states for
// E, E-1 and E-2 out of the cache, so rewriting E during the walk computes it
// from whichever of those the walk has not replaced yet: the stale pre-reorg
// copies. Deferring every rewrite until the walk has finished means each one
// reads states that have all been brought up to date.
//
// Ascending order is the second half. ProcessStateTransitionMetrics already
// waits for epoch-1 to finish before starting, because ProcessAttestations
// writes ManualReward onto block objects that the following epoch reads back
// (goteth#242). Running E before E-1 satisfies that barrier trivially - E-1 has
// not started - and then lets E-1 mutate blocks E has already read.
func (s *ChainAnalyzer) rewriteStateMetrics(epochs []phase0.Epoch) {
	// Make sure the states are present before deleting anything. Deferring the
	// rewrites until after the walk widened the gap between downloading a state
	// and using it, and HandleReorg holds no lock: a concurrent
	// AdvanceFinalized can CleanUpTo in between and evict one. Missing states
	// would make ProcessStateTransitionMetrics either block forever inside
	// StateHistory.Wait, holding processerBook slots (#245), or write nothing
	// at all - after the rows had already been deleted.
	//
	// Ensuring before the delete rather than before the process is what keeps
	// that last case from turning into a hole.
	ensureThenDelete := func(epoch phase0.Epoch) error {
		s.ensureDependencyStates(uint64(epoch))
		// Each replaced state was re-downloaded at its epoch's last slot,
		// before the walk reached the lower slots, so it still points at their
		// pre-reorg blocks. Point it at the blocks the walk downloaded, as
		// AdvanceFinalized does, before anything is derived from it. After
		// ensureDependencyStates, so the state and its blocks are in the cache
		// and the waits inside return at once rather than block on an evicted
		// epoch while handleReorgMu is held.
		if !s.downloadCache.StateHistory.Available(uint64(epoch)) {
			return fmt.Errorf("state %d is not in the cache, its blocks were not refreshed", epoch)
		}
		if err := s.downloadCache.RefreshStateBlocks(s.ctx, uint64(epoch)); err != nil {
			return fmt.Errorf("refreshing the blocks of state %d: %w", epoch, err)
		}
		return s.dbClient.DeleteStateMetrics(epoch)
	}
	rewriteInOrder(epochs, ensureThenDelete, s.ProcessStateTransitionMetrics)
}

// rewriteInOrder deletes and rewrites each epoch's metrics, lowest first, and
// deletes an epoch's rows immediately before rewriting them rather than
// clearing everything up front. Taking the two apart would leave every epoch
// after the first deleted and not yet written, which is the orphaning this
// branch exists to stop, for as long as the rewrites take.
//
// The delete and the process are passed in so the order can be asserted without
// a database or a beacon node.
func rewriteInOrder(epochs []phase0.Epoch, del func(phase0.Epoch) error, process func(phase0.Epoch) bool) {
	for _, epoch := range ascendingEpochs(epochs) {
		if err := del(epoch); err != nil {
			log.Errorf("could not delete metrics for epoch %d before rewriting them: %s", epoch, err)
		}
		log.Infof("rewriting metrics for epoch %d", epoch)
		process(epoch)
	}
}

// ascendingEpochs returns the epochs in the order they must be processed. The
// reorg walk collects them from the head downwards, which is the reverse of the
// order each epoch's inputs become correct in.
//
// It copies rather than sorting in place: the caller's slice records what the
// walk found, and reordering that under it would make the two disagree.
func ascendingEpochs(epochs []phase0.Epoch) []phase0.Epoch {
	ordered := make([]phase0.Epoch, len(epochs))
	copy(ordered, epochs)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	return ordered
}

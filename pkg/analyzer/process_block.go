package analyzer

import (
	"fmt"

	eth2_client_spec "github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/migalabs/goteth/pkg/spec"
)

var (
	slotProcesserTag = "slot="
)

func (s *ChainAnalyzer) ProcessBlock(slot phase0.Slot) {
	if !s.metrics.Block {
		return
	}
	routineKey := fmt.Sprintf("%s%d", slotProcesserTag, slot)
	s.processerBook.Acquire(routineKey) // register a new slot to process, good for monitoring

	block, err := s.downloadCache.BlockHistory.Wait(s.ctx, SlotTo[uint64](slot))
	if err != nil {
		s.processerBook.FreePage(routineKey)
		log.Errorf("context cancelled waiting for block at slot %d: %s", slot, err)
		return
	}
	// Held while the payload is read and its rows written, so a Gloas
	// reconciliation of this slot cannot replace the payload halfway through.
	unlock := s.payloadLocks.lock(slot)
	s.persistPayloadRows(block)

	s.processBLSToExecutionChanges(block)
	s.processDeposits(block)
	unlock()
	s.processerBook.FreePage(routineKey)
}

// persistPayloadRows writes the rows of a block that depend on its execution
// payload: the block row (payload columns, f_payload_revealed), its winning
// bid, its withdrawals and the EL data (transactions, deposit logs, blobs).
// The caller holds the slot's payloadLocks.
func (s *ChainAnalyzer) persistPayloadRows(block *spec.AgnosticBlock) {
	if err := s.dbClient.PersistBlocks([]spec.AgnosticBlock{*block}); err != nil {
		log.Errorf("error persisting blocks: %s", err.Error())
	}
	s.processWinningBid(block)

	s.processWithdrawals(block)

	s.ProcessETH1Data(block)
}

// processWinningBid stores the bid a Gloas block committed to as the winning
// row of its slot in t_execution_payload_bids. Gossip may never have carried
// it (a tie, or a bid handed straight to the proposer), and a self-build is
// never gossiped at all, so the block is the only source that always has it.
func (s *ChainAnalyzer) processWinningBid(block *spec.AgnosticBlock) {
	if record, ok := winningBidRecord(block); ok {
		if err := s.dbClient.PersistExecutionPayloadBids([]spec.ExecutionPayloadBidRecord{record}); err != nil {
			log.Errorf("error persisting the winning bid of slot %d: %s", block.Slot, err)
		}
	}
}

// winningBidRecord is the block-sourced bid row of a block, if it has one:
// only a proposed Gloas block commits to a bid.
func winningBidRecord(block *spec.AgnosticBlock) (spec.ExecutionPayloadBidRecord, bool) {
	if block == nil || !block.Proposed || block.PayloadBid == nil {
		return spec.ExecutionPayloadBidRecord{}, false
	}
	return spec.ExecutionPayloadBidRecord{
		Source: spec.BidSourceBlock,
		Bid:    *block.PayloadBid,
	}, true
}

func (s *ChainAnalyzer) ProcessETH1Data(block *spec.AgnosticBlock) {
	// Gloas: a withheld payload means the EL has no block for this slot.
	if block.PayloadBid != nil && !block.PayloadRevealed {
		return
	}
	if s.metrics.Transactions {
		receipts, err := s.cli.GetBlockReceipts(*block)
		if err != nil {
			log.Errorf("error getting slot %d receipts: %s", block.Slot, err.Error())
			return
		}

		err = s.processTransactions(block, receipts)
		if err != nil {
			log.Errorf("error processing transactions: %s", err.Error())
			return
		}

		// process eth1 deposits depends on processTransactions storing the receipts on the Agnostic transactions
		err = s.processETH1Deposits(block)
		if err != nil {
			log.Errorf("error processing eth1 deposits: %s", err.Error())
			return
		}
	}

	if block.HardForkVersion >= eth2_client_spec.DataVersionDeneb && s.metrics.BlobSidecars {
		s.processBlobSidecars(block)
	}
}

func (s *ChainAnalyzer) processETH1Deposits(block *spec.AgnosticBlock) error {
	var deposits []spec.ETH1Deposit
	for _, tx := range block.ExecutionPayload.AgnosticTransactions {
		for _, logEntry := range tx.Receipt.Logs {
			if logEntry.Address == s.beaconContractAddress { //&& logEntry.Topics[0] == common.HexToHash(spec.DepositEventTopic) {
				if len(logEntry.Topics) == 0 {
					log.Warnf("deposit log entry has no topics")
					continue
				}
				if logEntry.Topics[0].String() != spec.DepositEventTopic { // Added because on sepolia deposits have more than one log
					continue
				}
				if len(logEntry.Data) < spec.DepositEventDataLength {
					log.Warnf("deposit log entry has the incorrect length")
					continue
				}
				deposit := spec.ParseETH1DepositFromLog(logEntry, &tx)
				deposits = append(deposits, deposit)
			}
		}
	}

	if len(deposits) == 0 {
		return nil
	}
	err := s.dbClient.PersistETH1Deposits(deposits)
	if err != nil {
		log.Errorf("error persisting eth1 deposits: %s", err.Error())
	}
	return err
}

// Process consensus layer deposits
func (s *ChainAnalyzer) processDeposits(block *spec.AgnosticBlock) {
	if len(block.Deposits) == 0 {
		return
	}
	var deposits []spec.Deposit
	for i, item := range block.Deposits {
		deposits = append(deposits, spec.Deposit{
			Slot:                  block.Slot,
			EpochProcessed:        spec.EpochAtSlot(block.Slot),
			PublicKey:             item.Data.PublicKey,
			WithdrawalCredentials: item.Data.WithdrawalCredentials,
			Amount:                item.Data.Amount,
			Signature:             item.Data.Signature,
			Index:                 uint8(i),
		})
	}

	err := s.dbClient.PersistDeposits(deposits)
	if err != nil {
		log.Errorf("error persisting deposits: %s", err.Error())
	}

}

func (s *ChainAnalyzer) processBLSToExecutionChanges(block *spec.AgnosticBlock) {
	if len(block.BLSToExecutionChanges) == 0 {
		return
	}
	var blsToExecutionChanges []spec.BLSToExecutionChange
	for _, item := range block.BLSToExecutionChanges {
		blsToExecutionChanges = append(blsToExecutionChanges, spec.BLSToExecutionChange{
			Slot:               block.Slot,
			Epoch:              spec.EpochAtSlot(block.Slot),
			ValidatorIndex:     item.Message.ValidatorIndex,
			FromBLSPublicKey:   item.Message.FromBLSPubkey,
			ToExecutionAddress: item.Message.ToExecutionAddress,
		})
	}

	err := s.dbClient.PersistBLSToExecutionChanges(blsToExecutionChanges)
	if err != nil {
		log.Errorf("error persisting bls to execution changes: %s", err.Error())
	}
}

func (s *ChainAnalyzer) processWithdrawals(block *spec.AgnosticBlock) {
	// Gloas builder withdrawals go to their own table: their validator_index
	// is a flagged builder index, not a validator.
	withdrawals, builderWithdrawals := spec.SplitWithdrawals(block.Slot, block.ExecutionPayload.Withdrawals)

	err := s.dbClient.PersistWithdrawals(withdrawals)
	if err != nil {
		log.Errorf("error persisting withdrawals: %s", err.Error())
	}
	if len(builderWithdrawals) > 0 {
		if err := s.dbClient.PersistBuilderWithdrawals(builderWithdrawals); err != nil {
			log.Errorf("error persisting builder withdrawals: %s", err.Error())
		}
	}
}

func (s *ChainAnalyzer) processTransactions(block *spec.AgnosticBlock, receipts []*types.Receipt) error {

	txs, err := spec.ParseTransactionsFromBlock(*block, receipts)
	if err != nil {
		log.Errorf("error getting slot %d transactions: %s", block.Slot, err.Error())
		return err
	}
	block.ExecutionPayload.AgnosticTransactions = txs
	if len(txs) == 0 {
		return nil
	}
	err = s.dbClient.PersistTransactions(txs)
	if err != nil {
		log.Errorf("error persisting transactions: %s", err.Error())
	}
	return err
}

// recoverBlockReceipts retries fetching EL receipts for blocks where
// ProcessETH1Data failed to populate AgnosticTransactions.
// Called from processBlockRewards as a second chance before fee calculation.
// See https://github.com/migalabs/goteth/issues/251
func (s *ChainAnalyzer) recoverBlockReceipts(block *spec.AgnosticBlock) {
	if len(block.ExecutionPayload.AgnosticTransactions) > 0 {
		return // already populated
	}
	if len(block.ExecutionPayload.Transactions) == 0 {
		return // no transactions in block
	}
	if !s.metrics.Transactions {
		return // transactions metric not enabled
	}

	log.Warnf("slot %d: retrying receipt fetch for block reward calculation", block.Slot)
	receipts, err := s.cli.GetBlockReceipts(*block)
	if err != nil {
		log.Errorf("slot %d: receipt recovery failed: %s", block.Slot, err)
		return
	}
	txs, err := spec.ParseTransactionsFromBlock(*block, receipts)
	if err != nil {
		log.Errorf("slot %d: transaction parse failed during recovery: %s", block.Slot, err)
		return
	}
	block.ExecutionPayload.AgnosticTransactions = txs
	log.Infof("slot %d: recovered %d transaction receipts for fee calculation", block.Slot, len(txs))
}

func (s *ChainAnalyzer) processBlobSidecars(block *spec.AgnosticBlock) {
	var blobs []*spec.AgnosticBlobSidecar
	var err error

	if block.HardForkVersion >= eth2_client_spec.DataVersionFulu {
		blobs, err = s.cli.RequestFuluBlobs(block.Slot, block.Root)
	} else {
		blobs, err = s.cli.RequestBlobSidecars(block.Slot)
	}

	if err != nil {
		log.Errorf("could not download blobs for slot %d: %s", block.Slot, err)
	}
	if len(blobs) > 0 {
		// The block's own transaction list, not AgnosticTransactions: the
		// latter is filtered by which EL receipts arrived, and a missing
		// receipt would cost this slot every one of its blob attributions.
		if err := spec.AssignTxHashes(blobs, block.ExecutionPayload.Transactions); err != nil {
			log.Errorf("slot %d: could not attribute blob sidecars to transactions: %s", block.Slot, err)
		}
		s.dbClient.PersistBlobSidecars(blobs)
	}
}

// reconcileGloasPayloads aligns the payload of each Gloas block with what the
// canonical chain did with it. At download time a block only knows whether its
// envelope could be fetched, which is not the same thing: an envelope revealed
// too late is not applied, a slow node can 404 on one that was, and fork choice
// can flip a block between FULL and EMPTY without a chain_reorg event. The
// state settles it: execution_payload_availability marks the payloads applied
// by their canonical child.
//
// nextState records the status of every block before its own last one: the
// last proposed block before nextState's first one (in currentState, or in
// prevState when currentState's epoch had no block) and all but the last of
// nextState. The last one is settled by the following epoch's pass.
func (s *ChainAnalyzer) reconcileGloasPayloads(prevState, currentState, nextState *spec.AgnosticState) {
	if nextState.Version < eth2_client_spec.DataVersionGloas || len(nextState.PayloadAvailability) == 0 {
		return
	}
	for _, block := range settledGloasBlocks(prevState, currentState, nextState) {
		if !canonicalIn(nextState, block) {
			// A state downloaded during a reorg walk can still point at the
			// orphaned block of a slot the walk had not reached. Its bit
			// describes the canonical block, not this one.
			log.Warnf("slot %d: block %s is not in the state's chain, not settling its payload", block.Slot, block.Root)
			continue
		}
		s.settlePayload(block, nextState.PayloadApplied(block.Slot))
	}
}

// canonicalIn reports whether block is the block state's chain has at its
// slot. False when the state carries no block roots to tell.
func canonicalIn(state *spec.AgnosticState, block *spec.AgnosticBlock) bool {
	if len(state.BlockRoots) != spec.SlotsPerHistoricalRoot {
		return false
	}
	return state.GetBlockRootAtSlot(block.Slot) == block.Root
}

// settlePayload gives block the payload status the chain settled on and, when
// that changes it, rewrites the block's rows: the rows written from a payload
// that was not applied (transactions, withdrawals, deposit logs, blobs) are
// deleted, and those of a payload recovered late are written.
//
// The slot lock is held from the check to the last write, so ProcessBlock
// cannot read the payload while it is replaced, nor write the old rows back
// after they were deleted.
func (s *ChainAnalyzer) settlePayload(block *spec.AgnosticBlock, applied bool) {
	unlock := s.payloadLocks.lock(block.Slot)
	defer unlock()

	before := *block
	if !s.alignPayload(block, applied) {
		return
	}
	// The block row, the payload columns and the EL rows are block metrics:
	// with those disabled nothing was written, and the in-memory change is all
	// the rewards need.
	if !s.metrics.Block {
		return
	}
	s.deletePayloadRows(&before, block)
	s.persistPayloadRows(block)
}

// alignPayload recovers or drops block's payload so that PayloadRevealed says
// whether the chain applied it, and reports whether the block changed. A
// payload the chain applied but no node serves is left as it is, with an error.
// The caller holds the slot's payloadLocks.
func (s *ChainAnalyzer) alignPayload(block *spec.AgnosticBlock, applied bool) bool {
	if block.PayloadBid == nil || applied == block.PayloadRevealed {
		return false
	}
	if applied {
		if err := s.cli.RecoverExecutionPayload(block); err != nil {
			log.Errorf("slot %d: %s", block.Slot, err)
			return false
		}
		log.Warnf("slot %d: payload applied by the chain but missed at download, recovered", block.Slot)
		return true
	}
	log.Warnf("slot %d: payload envelope was revealed but not applied by the chain, dropping it", block.Slot)
	block.DropExecutionPayload()
	return true
}

// deletePayloadRows deletes what was written for a slot before its block
// changed to current: the slot's block metrics (block row, transactions,
// withdrawals, blobs), for Gloas its builder withdrawals and block-sourced
// winning bid (gossiped bids stay), and the deposit logs of a Gloas payload
// current no longer carries, which are keyed by EL block rather than slot.
func (s *ChainAnalyzer) deletePayloadRows(old, current *spec.AgnosticBlock) {
	if err := s.dbClient.DeleteBlockMetrics(old.Slot); err != nil {
		log.Errorf("slot %d: could not delete the rows of the replaced block: %s", old.Slot, err)
	}
	// Whatever happened above: a failed delete must not leave the replaced
	// block's winning bid next to the new one. Only Gloas blocks have a bid or
	// builder withdrawals, so a pre-Gloas rewrite sends no DELETE to their
	// tables.
	if old.PayloadBid != nil || current.PayloadBid != nil {
		if err := s.dbClient.DeleteBlockExecutionPayloadBids(old.Slot); err != nil {
			log.Errorf("slot %d: could not delete the winning bid of the replaced block: %s", old.Slot, err)
		}
		if err := s.dbClient.DeleteBuilderWithdrawals(old.Slot); err != nil {
			log.Errorf("slot %d: could not delete the builder withdrawals of the replaced block: %s", old.Slot, err)
		}
	}
	number, hash, dropped := droppedPayloadELBlock(old, current)
	if !dropped {
		return
	}
	if s.metrics.Transactions { // deposit logs are only read with the transactions metric
		if err := s.dbClient.DeleteETH1Deposits(number, hash); err != nil {
			log.Errorf("slot %d: could not delete the deposit logs of the replaced payload: %s", old.Slot, err)
		}
	}
	s.restoreCarriedRows(old.Slot)
}

// restoreCarriedRows writes again the withdrawals and deposit logs of the
// first revealed payload after a dropped one.
//
// A payload the chain did not apply leaves its withdrawals owed: the next
// payload carries the same ones, with the same withdrawal indices, and on the
// same EL block number. t_withdrawals and t_builder_withdrawals are keyed by
// withdrawal index alone and t_eth1_deposits by block number and deposit
// index, so the two copies can
// collapse into one row, and which one survives depends on insertion order,
// which historical mode does not fix. Deleting the dropped slot's rows can
// then delete the carrying payload's only copy. Writing that payload's rows
// after the delete puts them back; when they were not affected it rewrites
// identical rows.
//
// The carrier is looked for among the cached blocks of the next two epochs. One
// not downloaded yet writes its rows when it is processed, after the delete.
func (s *ChainAnalyzer) restoreCarriedRows(dropped phase0.Slot) {
	if !s.metrics.Block {
		return // nothing was written, the reorg paths call this regardless
	}
	findCarrier(dropped, func(slot phase0.Slot) bool {
		// Slots ascend from the caller's, so a caller holding its own slot's
		// lock takes this one in a fixed order (see slotLocks).
		unlock := s.payloadLocks.lock(slot)
		defer unlock()
		// Read under the lock, so a reorg replacing this block cannot hand
		// over the orphan; and without waiting, so an evicted slot is skipped
		// rather than waited for with the caller's lock held.
		block, ok := s.downloadCache.BlockHistory.Get(uint64(slot))
		if !ok || !carriesRevealedPayload(block) {
			return false
		}
		s.processWithdrawals(block)
		if s.metrics.Transactions {
			// From the receipts already parsed for this block: no EL request.
			_ = s.processETH1Deposits(block)
		}
		return true
	})
}

// findCarrier calls carries on each slot of the two epochs after dropped, in
// order, until one reports that it carried the dropped payload's withdrawals.
func findCarrier(dropped phase0.Slot, carries func(phase0.Slot) bool) {
	for slot := dropped + 1; slot <= dropped+2*spec.SlotsPerEpoch; slot++ {
		if carries(slot) {
			return
		}
	}
}

// carriesRevealedPayload reports whether block is a proposed Gloas block
// whose payload was revealed, the only kind that can carry the withdrawals a
// dropped payload left owed.
func carriesRevealedPayload(block *spec.AgnosticBlock) bool {
	return block != nil && block.Proposed && block.PayloadBid != nil && block.PayloadRevealed
}

// droppedPayloadELBlock returns the EL block number and hash of old's Gloas
// payload when current does not carry that payload, the block whose deposit
// logs are no longer part of the chain. The hash is formatted as the deposit
// rows were written (common.Hash.String of the log).
//
// Gloas only. Before it the slot rewrite is what it always was, and adding a
// DELETE to every pre-Gloas reorg would change mainnet for rows that are
// almost never there.
func droppedPayloadELBlock(old, current *spec.AgnosticBlock) (uint64, string, bool) {
	if old.PayloadBid == nil || !old.HasExecutionPayload() {
		return 0, "", false
	}
	if current.HasExecutionPayload() && current.ExecutionBlockHash() == old.ExecutionBlockHash() {
		return 0, "", false
	}
	return old.ExecutionPayload.BlockNumber, common.Hash(old.ExecutionBlockHash()).String(), true
}

// payloadAppliedByChild reports whether child, the next proposed block of the
// same chain, applied block's payload, and whether that can be told at all.
// It is the test process_parent_execution_payload sets the parent's
// execution_payload_availability bit on: the child's bid builds on the block
// hash the parent's bid committed to.
// https://github.com/ethereum/consensus-specs/blob/v1.7.0-beta.6/specs/gloas/beacon-chain.md#new-process_parent_execution_payload
func payloadAppliedByChild(block, child *spec.AgnosticBlock) (applied, known bool) {
	if block == nil || child == nil || block.PayloadBid == nil || child.PayloadBid == nil {
		return false, false
	}
	if !block.Proposed || !child.Proposed || child.ParentRoot != block.Root {
		return false, false
	}
	return child.PayloadBid.ParentBlockHash == block.PayloadBid.BlockHash, true
}

// reorgPayloadStatus decides whether the payload of newBlock, as a reorg walk
// re-downloaded it, counts as applied, and whether that can be told at all.
//
// The child's bid says it when the walk has one (payloadAppliedByChild). The
// top block of the walk has no child yet, and no state records its payload
// either: execution_payload_availability is set by the child. For it, the
// status already known for the same block stands, so a late envelope the node
// serves now cannot bring back the rows of a payload a slower download, or the
// reconciliation, left out. Not when the earlier envelope fetch failed: that
// status says nothing. A different block, or one whose fetch failed, is left
// as downloaded, and the epoch's reconciliation settles it once its child
// exists.
func reorgPayloadStatus(oldBlock, newBlock, child *spec.AgnosticBlock) (applied, known bool) {
	if applied, known := payloadAppliedByChild(newBlock, child); known {
		return applied, true
	}
	if newBlock.PayloadBid != nil && newBlock.Proposed && oldBlock.Proposed && oldBlock.Root == newBlock.Root &&
		!oldBlock.PayloadFetchFailed {
		return oldBlock.PayloadRevealed, true
	}
	return false, false
}

// settledGloasBlocks returns the proposed Gloas blocks whose payload status
// nextState already records: the last proposed block before nextState's epoch
// and every proposed block of nextState except its last.
func settledGloasBlocks(prevState, currentState, nextState *spec.AgnosticState) []*spec.AgnosticBlock {
	settled := make([]*spec.AgnosticBlock, 0, len(nextState.Blocks)+1)
	last := spec.LastProposedBlock(currentState, prevState)
	for _, block := range nextState.Blocks {
		if !block.Proposed {
			continue
		}
		if last != nil && last.PayloadBid != nil {
			settled = append(settled, last)
		}
		last = block
	}
	return settled
}

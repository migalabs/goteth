package db

import (
	"fmt"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

var (
	epochsTable      = "t_epoch_metrics_summary"
	insertEpochQuery = `
	INSERT INTO %s (
		f_epoch,
		f_slot,
		f_num_att,
		f_num_att_vals,
		f_num_vals,
		f_num_compounding_vals,
		f_total_balance_eth,
		f_att_effective_balance_eth,
		f_source_att_effective_balance_eth,
		f_target_att_effective_balance_eth,
		f_head_att_effective_balance_eth,
		f_total_effective_balance_eth,
		f_missing_source,
		f_missing_target,
		f_missing_head,
		f_timestamp,
		f_num_slashed_vals,
		f_num_active_vals,
		f_num_exited_vals,
		f_num_in_activation_vals,
		f_sync_committee_participation,
		f_deposits_num,
		f_total_deposits_amount,
		f_withdrawals_num,
		f_total_withdrawals_amount,
		f_new_proposer_slashings,
		f_new_attester_slashings,
		f_consolidation_requests_num,
		f_deposit_requests_num,
		f_withdrawal_requests_num,
		f_consolidations_processed_num,
		f_consolidations_processed_amount	
		)
		VALUES`

	selectLastEpochQuery = `
		SELECT f_epoch
		FROM %s
		ORDER BY f_epoch DESC
		LIMIT 1`

	deleteEpochsQuery = `
		DELETE FROM %s
		WHERE f_epoch = $1;
`
)

func epochsInput(epochs []spec.Epoch) proto.Input {
	// one object per column
	var (
		f_epoch                            proto.ColUInt64
		f_slot                             proto.ColUInt64
		f_num_att                          proto.ColUInt64
		f_num_att_vals                     proto.ColUInt64
		f_num_vals                         proto.ColUInt64
		f_num_compounding_vals             proto.ColUInt64
		f_total_balance_eth                proto.ColFloat32
		f_att_effective_balance_eth        proto.ColUInt64
		f_source_att_effective_balance_eth proto.ColUInt64
		f_target_att_effective_balance_eth proto.ColUInt64
		f_head_att_effective_balance_eth   proto.ColUInt64
		f_total_effective_balance_eth      proto.ColUInt64
		f_missing_source                   proto.ColUInt64
		f_missing_target                   proto.ColUInt64
		f_missing_head                     proto.ColUInt64
		f_timestamp                        proto.ColUInt64
		f_num_slashed_vals                 proto.ColUInt64
		f_num_active_vals                  proto.ColUInt64
		f_num_exited_vals                  proto.ColUInt64
		f_num_in_activation_vals           proto.ColUInt64
		f_sync_committee_participation     proto.ColUInt64
		f_deposits_num                     proto.ColUInt64
		f_total_deposits_amount            proto.ColUInt64
		f_withdrawals_num                  proto.ColUInt64
		f_total_withdrawals_amount         proto.ColUInt64
		f_new_proposer_slashings           proto.ColUInt64
		f_new_attester_slashings           proto.ColUInt64
		f_consolidation_requests_num       proto.ColUInt64
		f_deposit_requests_num             proto.ColUInt64
		f_withdrawal_requests_num          proto.ColUInt64
		f_consolidations_processed_num     proto.ColUInt64
		f_consolidations_processed_amount  proto.ColUInt64
	)

	for _, epoch := range epochs {
		f_epoch.Append(uint64(epoch.Epoch))
		f_slot.Append(uint64(epoch.Slot))
		f_num_att.Append(uint64(epoch.NumAttestations))
		f_num_att_vals.Append(uint64(epoch.NumAttValidators))
		f_num_vals.Append(uint64(epoch.NumValidators))
		f_num_compounding_vals.Append(epoch.NumCompoundingVals)
		f_total_balance_eth.Append(float32(epoch.TotalBalance))
		f_att_effective_balance_eth.Append(uint64(epoch.AttEffectiveBalance))
		f_source_att_effective_balance_eth.Append(uint64(epoch.SourceAttEffectiveBalance))
		f_target_att_effective_balance_eth.Append(uint64(epoch.TargetAttEffectiveBalance))
		f_head_att_effective_balance_eth.Append(uint64(epoch.HeadAttEffectiveBalance))
		f_total_effective_balance_eth.Append(uint64(epoch.TotalEffectiveBalance))
		f_missing_source.Append(uint64(epoch.MissingSource))
		f_missing_target.Append(uint64(epoch.MissingTarget))
		f_missing_head.Append(uint64(epoch.MissingHead))
		f_timestamp.Append(uint64(epoch.Timestamp))
		f_num_slashed_vals.Append(uint64(epoch.NumSlashedVals))
		f_num_active_vals.Append(uint64(epoch.NumActiveVals))
		f_num_exited_vals.Append(uint64(epoch.NumExitedVals))
		f_num_in_activation_vals.Append(uint64(epoch.NumInActivationVals))
		f_sync_committee_participation.Append(epoch.SyncCommitteeParticipation)
		f_deposits_num.Append(uint64(epoch.DepositsNum))
		f_total_deposits_amount.Append(uint64(epoch.TotalDepositsAmount))
		f_withdrawals_num.Append(uint64(epoch.WithdrawalsNum))
		f_total_withdrawals_amount.Append(uint64(epoch.TotalWithdrawalsAmount))
		f_new_proposer_slashings.Append(uint64(epoch.NewProposerSlashings))
		f_new_attester_slashings.Append(uint64(epoch.NewAttesterSlashings))
		f_consolidation_requests_num.Append(uint64(epoch.ConsolidationRequestsNum))
		f_deposit_requests_num.Append(uint64(epoch.DepositRequestsNum))
		f_withdrawal_requests_num.Append(uint64(epoch.WithdrawalRequestsNum))
		f_consolidations_processed_num.Append(epoch.ConsolidationsProcessedNum)
		f_consolidations_processed_amount.Append(uint64(epoch.ConsolidationsProcessedAmount))
	}

	return proto.Input{
		{Name: "f_epoch", Data: f_epoch},
		{Name: "f_slot", Data: f_slot},
		{Name: "f_num_att", Data: f_num_att},
		{Name: "f_num_att_vals", Data: f_num_att_vals},
		{Name: "f_num_vals", Data: f_num_vals},
		{Name: "f_num_compounding_vals", Data: f_num_compounding_vals},
		{Name: "f_total_balance_eth", Data: f_total_balance_eth},
		{Name: "f_att_effective_balance_eth", Data: f_att_effective_balance_eth},
		{Name: "f_source_att_effective_balance_eth", Data: f_source_att_effective_balance_eth},
		{Name: "f_target_att_effective_balance_eth", Data: f_target_att_effective_balance_eth},
		{Name: "f_head_att_effective_balance_eth", Data: f_head_att_effective_balance_eth},
		{Name: "f_total_effective_balance_eth", Data: f_total_effective_balance_eth},
		{Name: "f_missing_source", Data: f_missing_source},
		{Name: "f_missing_target", Data: f_missing_target},
		{Name: "f_missing_head", Data: f_missing_head},
		{Name: "f_timestamp", Data: f_timestamp},
		{Name: "f_num_slashed_vals", Data: f_num_slashed_vals},
		{Name: "f_num_active_vals", Data: f_num_active_vals},
		{Name: "f_num_exited_vals", Data: f_num_exited_vals},
		{Name: "f_num_in_activation_vals", Data: f_num_in_activation_vals},
		{Name: "f_sync_committee_participation", Data: f_sync_committee_participation},
		{Name: "f_deposits_num", Data: f_deposits_num},
		{Name: "f_total_deposits_amount", Data: f_total_deposits_amount},
		{Name: "f_withdrawals_num", Data: f_withdrawals_num},
		{Name: "f_total_withdrawals_amount", Data: f_total_withdrawals_amount},
		{Name: "f_new_proposer_slashings", Data: f_new_proposer_slashings},
		{Name: "f_new_attester_slashings", Data: f_new_attester_slashings},
		{Name: "f_consolidation_requests_num", Data: f_consolidation_requests_num},
		{Name: "f_deposit_requests_num", Data: f_deposit_requests_num},
		{Name: "f_withdrawal_requests_num", Data: f_withdrawal_requests_num},
		{Name: "f_consolidations_processed_num", Data: f_consolidations_processed_num},
		{Name: "f_consolidations_processed_amount", Data: f_consolidations_processed_amount},
	}
}

func (p *DBService) PersistEpochs(data []spec.Epoch) error {
	persistObj := PersistableObject[spec.Epoch]{
		input: epochsInput,
		table: epochsTable,
		query: insertEpochQuery,
	}

	for _, item := range data {
		persistObj.Append(item)
	}

	err := p.Persist(persistObj.ExportPersist())
	if err != nil {
		log.Errorf("error persisting epoch: %s", err.Error())
	}
	return err
}

func (p *DBService) RetrieveLastEpoch() (phase0.Epoch, error) {

	var dest []struct {
		F_epoch uint64 `ch:"f_epoch"`
	}

	err := p.highSelect(
		fmt.Sprintf(selectLastEpochQuery, epochsTable),
		&dest)

	if len(dest) > 0 {
		return phase0.Epoch(dest[0].F_epoch), err
	}
	return 0, err

}

// DeleteStateMetrics removes rows ahead of ProcessStateTransitionMetrics(epoch)
// rewriting them. Every row it deletes must be one that the same call writes
// back; deleting anything else leaves a hole nothing fills.
//
// ProcessStateTransitionMetrics(E) writes the epoch row for E-1 (ExportToEpoch
// uses CurrentState.Epoch), the proposer duties for E and the validator rewards
// for E (both use NextState.Epoch). It writes nothing for E's own epoch row,
// nor for the rewards of E+1 and E+2: those belong to the processing of E+1 and
// E+2.
//
// The reverse does not hold, and is not required here. That call also writes
// slashings, deposits, consolidations, withdrawal and deposit requests,
// validator last status, block rewards and pool metrics, none of which are
// deleted first. Those are left as they were before this change.
//
// This used to delete those three as well. When the changed epoch sat close to
// the finalized boundary, AdvanceFinalized skipped E+1 and E+2 (they are not
// below finalizedEpoch yet) and nothing ever rewrote them, leaving permanent
// holes: epoch_metrics(E) absent with E-1 and E+1 present, and
// t_validator_rewards_summary empty for E+1 and E+2. Six such holes were live
// on mainnet, all matching that signature exactly (migalabs/goteth#285).
//
// Rows belonging to E+1 and E+2 are deleted and rewritten when those epochs are
// processed, which AdvanceFinalized now guarantees by carrying them over to a
// later invocation if it cannot reach them in this one.
// EpochRowWrittenBy returns the epoch row that processing the given epoch
// writes, and whether there is one at all.
//
// Processing epoch E writes the row for E-1. Processing epoch 0 writes no epoch
// row: there is nothing before genesis. phase0.Epoch is unsigned, so computing
// 0-1 wraps to the maximum uint64 and would address a row that cannot exist -
// harmless today only because nothing matches it, which is not a property worth
// relying on.
func EpochRowWrittenBy(epoch phase0.Epoch) (phase0.Epoch, bool) {
	if epoch == 0 {
		return 0, false
	}
	return epoch - 1, true
}

func (s *DBService) DeleteStateMetrics(epoch phase0.Epoch) error {
	// The epoch row written by this epoch's processing is the one for epoch-1.
	if row, ok := EpochRowWrittenBy(epoch); ok {
		if err := s.Delete(DeletableObject{
			query: deleteEpochsQuery,
			table: epochsTable,
			args:  []any{row},
		}); err != nil {
			return err
		}
	}

	// Proposer duties are written using nextState, so they belong to epoch.
	if err := s.Delete(DeletableObject{
		query: deleteProposerDutiesQuery,
		table: proposerDutiesTable,
		args:  []any{epoch},
	}); err != nil {
		return err
	}

	// Validator rewards (written at nextState, so they belong to epoch) are
	// not deleted here. t_validator_rewards_summary is a ReplacingMergeTree on
	// (f_epoch, f_val_idx), so the rewrite replaces each row: the last insert
	// wins at merge time and FINAL reads see it at once. A DELETE on it is a
	// mutation over every part of the table, whatever the epoch: on Hoodi
	// (1.2M validators, 1.4 TiB unpartitioned) each one read about 1 TiB and
	// took 210 s on up to 13 cores, once per rewritten epoch.
	// If the rewrite fails, the old rows stay (stale, not missing) until the
	// carried epoch is rewritten. Non-FINAL reads may count an epoch twice
	// until the old and new parts merge.

	return nil
}

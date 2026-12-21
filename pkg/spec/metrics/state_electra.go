package metrics

import (
	"bytes"
	"fmt"
	"math"

	"slices"

	ethspec "github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/capella"
	"github.com/attestantio/go-eth2-client/spec/electra"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

type ElectraMetrics struct {
	DenebMetrics
}

func NewElectraMetrics(
	nextState *spec.AgnosticState,
	currentState *spec.AgnosticState,
	prevState *spec.AgnosticState) (ElectraMetrics, error) {

	electraObj := ElectraMetrics{}

	electraObj.InitBundle(nextState, currentState, prevState)
	if err := electraObj.PreProcessBundle(); err != nil {
		return electraObj, err
	}

	return electraObj, nil
}

func (p *ElectraMetrics) InitBundle(nextState *spec.AgnosticState,
	currentState *spec.AgnosticState,
	prevState *spec.AgnosticState) {
	p.baseMetrics.NextState = nextState
	p.baseMetrics.CurrentState = currentState
	p.baseMetrics.PrevState = prevState
	p.baseMetrics.MaxBlockRewards = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.baseMetrics.MaxSlashingRewards = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.baseMetrics.InclusionDelays = make([]int, len(p.baseMetrics.NextState.Validators))
	p.baseMetrics.MaxAttesterRewards = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.MaxSyncCommitteeRewards = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.SyncCommitteeParticipation = make(map[phase0.ValidatorIndex]uint8)
}

func (p *ElectraMetrics) PreProcessBundle() error {

	if !p.baseMetrics.CurrentState.EmptyStateRoot() &&
		p.baseMetrics.NextState.Version >= ethspec.DataVersionGloas {
		applyGloasWithdrawals(p.baseMetrics.PrevState, p.baseMetrics.CurrentState, p.baseMetrics.NextState)
	}

	if !p.baseMetrics.CurrentState.EmptyStateRoot() {
		if err := p.ProcessAttestations(); err != nil {
			return err
		}
		p.processPendingDeposits()

		// The epoch row for CurrentState.Epoch reads its deposit counters from
		// CurrentState, but they were accumulated an epoch earlier, while that
		// object was NextState. Reorg handling deletes and re-downloads states
		// (AdvanceFinalized, ensureDependencyStates) and RefreshBlocks zeroes
		// these counters outright, so the object serving as CurrentState here is
		// not always the one that was accumulated. When it is not, the counters
		// read as exactly zero while t_deposits holds the rows.
		//
		// Recompute from the state itself, which is deterministic and costs
		// nothing on the common path where the object survived (#287): the
		// function returns immediately for a state that has already been
		// through it.
		p.processPendingDepositsFor(p.baseMetrics.CurrentState)

		// The consolidation counters have the same lifecycle and the same
		// failure: ConsolidationsProcessedNum and ConsolidationsProcessedAmount
		// are read from CurrentState in standard.go but accumulated an epoch
		// earlier against NextState, so a re-downloaded object reports zero
		// while t_consolidations holds the rows. This runs before the
		// ConsolidatedAmounts maps are cleared below, so only the epoch-row
		// counters survive it; the per-validator reward maps are rebuilt by
		// processConsolidationsForRewardCalculation as before.
		p.processPendingConsolidationsFor(p.baseMetrics.CurrentState)

		// FIX: Clear state maps before processing (state objects are reused between iterations)
		p.baseMetrics.CurrentState.ConsolidatedAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
		p.baseMetrics.CurrentState.ConsolidatedOutAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
		p.baseMetrics.CurrentState.DepositedAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
		// Process balance-affecting operations that happen during epoch transition
		p.processExcessActiveBalanceRestructuring(p.baseMetrics.CurrentState, p.baseMetrics.NextState)
		p.processConsolidationsForRewardCalculation(p.baseMetrics.CurrentState, p.baseMetrics.NextState)
		p.processDepositsForRewardCalculation(p.baseMetrics.CurrentState, p.baseMetrics.NextState)
		p.processPendingConsolidations()
		if !p.baseMetrics.PrevState.EmptyStateRoot() {
			// block rewards
			p.ProcessSlashings()
			p.ProcessSyncAggregates()
			p.processConsolidationRequests()
			p.processWithdrawalRequests()
			p.processDepositRequests()
			p.GetMaxFlagIndexDeltas()
			if err := p.ProcessInclusionDelays(); err != nil {
				return err
			}
		}
	}
	return nil
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-get_pending_balance_to_withdraw
func getPendingBalanceToWithdraw(state *spec.AgnosticState, validatorIndex phase0.ValidatorIndex) phase0.Gwei {
	total := phase0.Gwei(0)
	for _, withdrawal := range state.PendingPartialWithdrawals {
		if withdrawal.ValidatorIndex == validatorIndex {
			total += withdrawal.Amount
		}
	}
	return total
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-has_compounding_withdrawal_credential
func hasCompoundingWithdrawalCredential(validator *phase0.Validator) bool {
	return validator.WithdrawalCredentials[0] == spec.CompoundingWithdrawalPrefix
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/capella/beacon-chain.md#has_eth1_withdrawal_credential
func hasEth1WithdrawalCredential(validator *phase0.Validator) bool {
	return validator.WithdrawalCredentials[0] == spec.Eth1AddressWithdrawalPrefix
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-has_compounding_withdrawal_credential
func hasExecutionWithdrawalCredential(validator *phase0.Validator) bool {
	return hasCompoundingWithdrawalCredential(validator) || hasEth1WithdrawalCredential(validator)
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-get_balance_churn_limit
func getBalanceChurnLimit(state *spec.AgnosticState) uint64 {
	// Return the churn limit for the current epoch.
	churn := spec.Uint64Max(
		spec.MinPerEpochChurnLimitElectra,
		uint64(state.TotalActiveBalance)/spec.ChurnLimitQuotient,
	)
	return churn - churn%uint64(spec.EffectiveBalanceInc)
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-get_activation_exit_churn_limit
func getActivationExitChurnLimit(state *spec.AgnosticState) uint64 {
	// Return the churn limit for the current epoch dedicated to activations and exits.
	balanceChurnLimit := getBalanceChurnLimit(state)
	return spec.Uint64Min(
		spec.MaxPerEpochActivationExitChurnLimitElectra,
		balanceChurnLimit,
	)
}

// https://github.com/ethereum/consensus-specs/blob/v1.7.0-beta.6/specs/gloas/beacon-chain.md#new-get_activation_churn_limit
func getActivationChurnLimitGloas(state *spec.AgnosticState) uint64 {
	churn := spec.Uint64Max(
		spec.MinPerEpochChurnLimitElectra,
		uint64(state.TotalActiveBalance)/spec.ChurnLimitQuotientGloas,
	)
	churn = churn - churn%uint64(spec.EffectiveBalanceInc)
	return spec.Uint64Min(spec.MaxPerEpochActivationChurnLimitGloas, churn)
}

// https://github.com/ethereum/consensus-specs/blob/v1.7.0-beta.6/specs/gloas/beacon-chain.md#modified-get_consolidation_churn_limit
func getConsolidationChurnLimitGloas(state *spec.AgnosticState) uint64 {
	churn := uint64(state.TotalActiveBalance) / spec.ConsolidationChurnLimitQuotientGloas
	return churn - churn%uint64(spec.EffectiveBalanceInc)
}

// depositChurnLimit is the churn process_pending_deposits consumes: the
// activation/exit churn up to Fulu, the activation-only churn from Gloas
// (EIP-8061). The epoch transition runs with the rules of the state's fork.
func depositChurnLimit(state *spec.AgnosticState) uint64 {
	if state.Version >= ethspec.DataVersionGloas {
		return getActivationChurnLimitGloas(state)
	}
	return getActivationExitChurnLimit(state)
}

// consolidationChurnLimit dispatches get_consolidation_churn_limit by fork.
func consolidationChurnLimit(state *spec.AgnosticState) uint64 {
	return consolidationChurnLimitFor(state.Version, state)
}

// consolidationChurnLimitFor applies the rules of fork version to state's
// total active balance.
func consolidationChurnLimitFor(version ethspec.DataVersion, state *spec.AgnosticState) uint64 {
	if version >= ethspec.DataVersionGloas {
		return getConsolidationChurnLimitGloas(state)
	}
	return getConsolidationChurnLimit(state)
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-get_consolidation_churn_limit
func getConsolidationChurnLimit(state *spec.AgnosticState) uint64 {
	// Return the churn limit for the current epoch dedicated to consolidations.
	balanceChurnLimit := getBalanceChurnLimit(state)
	activationExitChurnLimit := getActivationExitChurnLimit(state)
	return balanceChurnLimit - activationExitChurnLimit
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-is_valid_switch_to_compounding_request
// Added params to avoid looping through all validators twice
func isValidSwitchToCompoundingRequest(
	state *spec.AgnosticState,
	consolidationRequest *electra.ConsolidationRequest,
	sourcePubkeyExists bool,
	sourceValidator *phase0.Validator,
) bool {
	// Switch to compounding requires source and target be equal
	if consolidationRequest.SourcePubkey != consolidationRequest.TargetPubkey {
		return false
	}

	// Verify pubkey exists
	if !sourcePubkeyExists {
		return false
	}

	// Verify request has been authorized
	if !bytes.Equal(sourceValidator.WithdrawalCredentials[12:], consolidationRequest.SourceAddress[:]) {
		return false
	}

	// Verify source withdrawal credentials
	if !hasEth1WithdrawalCredential(sourceValidator) {
		return false
	}

	// Verify the source is active
	currentEpoch := state.Epoch
	if !spec.IsActive(*sourceValidator, currentEpoch) {
		return false
	}

	// Verify exit for source has not been initiated
	if sourceValidator.ExitEpoch != phase0.Epoch(spec.FarFutureEpoch) {
		return false
	}

	return true
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-process_consolidation_request
func (p ElectraMetrics) processConsolidationRequest(consolidationRequest *electra.ConsolidationRequest) spec.ConsolidationRequestResult {
	currentState := p.baseMetrics.CurrentState

	// Adaptation. This process is done on isValidSwitchToCompoundingRequest and processConsolidationRequest on the spec. Its unnecessary to do it twice.
	sourcePubkeyExists := false
	sourceValidator := &phase0.Validator{}
	sourceValidatorIndex := phase0.ValidatorIndex(0)
	targetPubkeyExists := false
	targetValidator := &phase0.Validator{}
	for index, validator := range currentState.Validators {
		if validator.PublicKey == consolidationRequest.SourcePubkey {
			sourcePubkeyExists = true
			sourceValidator = validator
			sourceValidatorIndex = phase0.ValidatorIndex(index)
		}
		if validator.PublicKey == consolidationRequest.TargetPubkey {
			targetPubkeyExists = true
			targetValidator = validator
		}
	}

	if isValidSwitchToCompoundingRequest(currentState, consolidationRequest, sourcePubkeyExists, sourceValidator) {
		return spec.ConsolidationRequestResultSuccess
	}

	// Verify that source != target, so a consolidation cannot be used as an exit.
	if consolidationRequest.SourcePubkey == consolidationRequest.TargetPubkey {
		return spec.ConsolidationRequestResultRequestUsedAsExit
	}
	// If the pending consolidations queue is full, consolidation requests are ignored
	if uint64(len(currentState.PendingConsolidations)) == spec.PendingConsolidationsLimit {
		return spec.ConsolidationRequestResultQueueFull
	}
	// If there is too little available consolidation churn limit, consolidation requests are ignored
	// The requests are processed in NextState's blocks, so its fork rules apply
	// (at the Gloas fork epoch CurrentState is still Fulu).
	version := currentState.Version
	if p.baseMetrics.NextState != nil {
		version = p.baseMetrics.NextState.Version
	}
	churnLimit := consolidationChurnLimitFor(version, currentState)
	if churnLimit <= spec.MinActivationBalance {
		return spec.ConsolidationRequestResultTotalBalanceTooLow
	}

	if !sourcePubkeyExists {
		return spec.ConsolidationRequestResultSrcNotFound
	}
	if !targetPubkeyExists {
		return spec.ConsolidationRequestResultTgtNotFound
	}

	// Verify source withdrawal credentials
	hasCorrectCredential := hasExecutionWithdrawalCredential(sourceValidator)

	isCorrectSourceAddress := bytes.Equal(sourceValidator.WithdrawalCredentials[12:], consolidationRequest.SourceAddress[:])
	if !(hasCorrectCredential && isCorrectSourceAddress) {
		return spec.ConsolidationRequestResultSrcInvalidCredentials
	}

	// Verify that target has compounding withdrawal credentials
	if !hasCompoundingWithdrawalCredential(targetValidator) {
		return spec.ConsolidationRequestResultTgtNotCompounding
	}

	// Verify the source and the target are active
	currentEpoch := currentState.Epoch
	if !spec.IsActive(*sourceValidator, currentEpoch) {
		return spec.ConsolidationRequestResultSrcNotActive
	}
	if !spec.IsActive(*targetValidator, currentEpoch) {
		return spec.ConsolidationRequestResultTgtNotActive
	}

	// Verify exits for source and target have not been initiated
	alreadyConsolidated := slices.Contains(currentState.NewExitingValidators, sourceValidatorIndex)
	if sourceValidator.ExitEpoch != phase0.Epoch(spec.FarFutureEpoch) || alreadyConsolidated {
		return spec.ConsolidationRequestResultSrcExitAlreadyInitiated
	}
	if targetValidator.ExitEpoch != phase0.Epoch(spec.FarFutureEpoch) {
		return spec.ConsolidationRequestResultTgtExitAlreadyInitiated
	}

	// Verify the source has been active long enough
	if uint64(currentEpoch) < uint64(sourceValidator.ActivationEpoch)+spec.ShardCommitteePeriod {
		return spec.ConsolidationRequestResultSrcNotOldEnough
	}

	// Verify the source has no pending withdrawals in the queue
	pendingBalanceToWithdraw := getPendingBalanceToWithdraw(currentState, sourceValidatorIndex)
	if pendingBalanceToWithdraw > 0 {
		return spec.ConsolidationRequestResultSrcHasPendingWithdrawal
	}

	currentState.NewExitingValidators = append(currentState.NewExitingValidators, sourceValidatorIndex)
	currentState.PendingConsolidations = append(currentState.PendingConsolidations, &electra.PendingConsolidation{}) // Won't be processed, just used to check the queue limit
	return spec.ConsolidationRequestResultSuccess
}

// The function obtains the result of the consolidation requests processing and adds it to the requests.
func (p ElectraMetrics) processConsolidationRequests() {
	var consolidationRequests []spec.ConsolidationRequest
	for _, block := range p.baseMetrics.NextState.Blocks {
		if block.ExecutionRequests == nil { // If not an electra+ block or if block was missed
			continue
		}
		for i, consolidationRequest := range block.ExecutionRequests.Consolidations {
			result := p.processConsolidationRequest(consolidationRequest)
			consolidationRequests = append(consolidationRequests, spec.ConsolidationRequest{
				Slot:          block.Slot,
				Index:         uint64(i),
				SourceAddress: consolidationRequest.SourceAddress,
				SourcePubkey:  consolidationRequest.SourcePubkey,
				TargetPubkey:  consolidationRequest.TargetPubkey,
				Result:        result,
			})
		}
	}
	p.baseMetrics.NextState.ConsolidationRequests = consolidationRequests
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-process_withdrawal_request
func (p ElectraMetrics) processWithdrawalRequest(withdrawalRequest *electra.WithdrawalRequest) spec.WithdrawalRequestResult {
	amount := withdrawalRequest.Amount
	isFullExitRequest := uint64(amount) == spec.FullExitRequestAmount
	state := p.baseMetrics.CurrentState
	// If partial withdrawal queue is full, only full exits are processed
	if uint64(len(state.PendingPartialWithdrawals)) == spec.PendingPartialWithdrawalsLimit && !isFullExitRequest {
		return spec.WithdrawalRequestResultQueueFull
	}

	// Verify pubkey exists
	requestPubkeyExists := false
	var validator *phase0.Validator
	validatorIndex := phase0.ValidatorIndex(0)
	for i, v := range state.Validators {
		if bytes.Equal(v.PublicKey[:], withdrawalRequest.ValidatorPubkey[:]) {
			requestPubkeyExists = true
			validator = v
			validatorIndex = phase0.ValidatorIndex(i)
			break
		}
	}
	if !requestPubkeyExists {
		return spec.WithdrawalRequestResultValidatorNotFound
	}

	// Verify withdrawal credentials
	hasCorrectCredential := hasExecutionWithdrawalCredential(validator)
	isCorrectSourceAddress := bytes.Equal(validator.WithdrawalCredentials[12:], withdrawalRequest.SourceAddress[:])
	if !(hasCorrectCredential && isCorrectSourceAddress) {
		return spec.WithdrawalRequestResultInvalidCredentials
	}

	// Verify the validator is active
	if !spec.IsActive(*validator, state.Epoch) {
		return spec.WithdrawalRequestResultValidatorNotActive
	}

	// Verify exit has not been initiated
	alreadyExiting := slices.Contains(state.NewExitingValidators, validatorIndex)
	if validator.ExitEpoch != phase0.Epoch(spec.FarFutureEpoch) || alreadyExiting {
		return spec.WithdrawalRequestResultExitAlreadyInitiated
	}

	// Verify the validator has been active long enough
	currentEpoch := state.Epoch
	if uint64(currentEpoch) < uint64(validator.ActivationEpoch)+spec.ShardCommitteePeriod {
		return spec.WithdrawalRequestResultValidatorNotOldEnough
	}

	pendingBalanceToWithdraw := getPendingBalanceToWithdraw(state, validatorIndex)

	if isFullExitRequest {
		// Only exit validator if it has no pending withdrawals in the queue
		if pendingBalanceToWithdraw == 0 {
			state.NewExitingValidators = append(state.NewExitingValidators, validatorIndex)
			return spec.WithdrawalRequestResultSuccess
		}
		return spec.WithdrawalRequestResultPendingWithdrawalExists
	}

	hasSufficientEffectiveBalance := validator.EffectiveBalance >= phase0.Gwei(spec.MinActivationBalance)
	hasExcessBalance := state.Balances[validatorIndex] > phase0.Gwei(spec.MinActivationBalance)+pendingBalanceToWithdraw

	// Only allow partial withdrawals with compounding withdrawal credentials
	if !hasCompoundingWithdrawalCredential(validator) {
		return spec.WithdrawalRequestResultValidatorNotCompounding
	}

	// Only allow partial withdrawals if the validator has sufficient effective balance
	if !hasSufficientEffectiveBalance {
		return spec.WithdrawalRequestResultInsufficientBalance
	}
	// and excess balance
	if !hasExcessBalance {
		return spec.WithdrawalRequestResultNoExcessBalance
	}
	state.PendingPartialWithdrawals = append(state.PendingPartialWithdrawals, &electra.PendingPartialWithdrawal{
		ValidatorIndex: validatorIndex,
		Amount:         amount,
	}) // Won't be processed, just used to check the queue limit
	return spec.WithdrawalRequestResultSuccess
}

// The function obtains the result of the withdrawal requests processing and adds it to the requests.
func (p ElectraMetrics) processWithdrawalRequests() {
	var withdrawalRequests []spec.WithdrawalRequest
	for _, block := range p.baseMetrics.NextState.Blocks {
		if block.ExecutionRequests == nil { // If not an electra+ block or if block was missed
			continue
		}
		for i, withdrawalRequest := range block.ExecutionRequests.Withdrawals {
			result := p.processWithdrawalRequest(withdrawalRequest)

			withdrawalRequests = append(withdrawalRequests, spec.WithdrawalRequest{
				Slot:            block.Slot,
				Index:           uint64(i),
				SourceAddress:   withdrawalRequest.SourceAddress,
				ValidatorPubkey: withdrawalRequest.ValidatorPubkey,
				Amount:          withdrawalRequest.Amount,
				Result:          result,
			})
		}
	}
	p.baseMetrics.NextState.WithdrawalRequests = withdrawalRequests
}

func (p ElectraMetrics) processDepositRequests() {
	for _, block := range p.baseMetrics.NextState.Blocks {
		if block.ExecutionRequests == nil { // If not an electra+ block or if block was missed
			continue
		}
		// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-process_deposit_request
		for _, d := range block.ExecutionRequests.Deposits {
			depositRequest := spec.DepositRequest{
				Slot:                  block.Slot,
				Pubkey:                d.Pubkey,
				WithdrawalCredentials: d.WithdrawalCredentials,
				Amount:                d.Amount,
				Signature:             d.Signature,
				Index:                 d.Index,
			}
			p.baseMetrics.NextState.DepositRequests = append(p.baseMetrics.NextState.DepositRequests, depositRequest)
		}
	}
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#modified-get_attesting_indices
func (p ElectraMetrics) GetAttestingIndices(attestation electra.Attestation) ([]phase0.ValidatorIndex, error) {
	output := make([]phase0.ValidatorIndex, 0)
	committeeIndices := attestation.CommitteeBits.BitIndices()
	committeeOffset := 0
	stateAtSlot, err := p.baseMetrics.GetStateAtSlot(attestation.Data.Slot)
	if err != nil {
		return nil, err
	}

	for _, committeeIndex := range committeeIndices {
		committee := stateAtSlot.EpochStructs.GetBeaconCommittee(attestation.Data.Slot, phase0.CommitteeIndex(committeeIndex))
		if committee == nil {
			// Committee data is missing (e.g. it failed to download). Returning an
			// error lets the caller stop gracefully instead of dereferencing nil
			// (see https://github.com/migalabs/goteth/issues/271).
			return nil, fmt.Errorf("missing beacon committee at slot %d committee %d", attestation.Data.Slot, committeeIndex)
		}
		for i, attesterIndex := range committee.Validators {
			// Check if the corresponding aggregation bit is set
			if attestation.AggregationBits.BitAt(uint64(committeeOffset + i)) {
				output = append(output, attesterIndex)
			}
		}
		committeeOffset += len(committee.Validators)
	}
	return output, nil
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#modified-process_attestation
func (p ElectraMetrics) ProcessAttestations() error {

	if p.baseMetrics.CurrentState.Blocks == nil { // only process attestations when CurrentState available
		return nil
	}

	currentEpochParticipation := make([][]bool, len(p.baseMetrics.CurrentState.Validators))
	nextEpochParticipation := make([][]bool, len(p.baseMetrics.NextState.Validators))

	blockList := p.baseMetrics.CurrentState.Blocks
	blockList = append(
		blockList,
		p.baseMetrics.NextState.Blocks...)

	for _, block := range blockList {

		for _, attestation := range block.ElectraAttestations {

			attReward := phase0.Gwei(0)
			slot := attestation.Data.Slot
			epochParticipation := nextEpochParticipation
			if slotInEpoch(slot, p.baseMetrics.CurrentState.Epoch) {
				epochParticipation = currentEpochParticipation
			}

			if slot < phase0.Slot(p.baseMetrics.CurrentState.Epoch)*spec.SlotsPerEpoch {
				continue
			}

			participationFlags := p.getParticipationFlags(*attestation, *block)
			attestingIndices, err := p.GetAttestingIndices(*attestation)
			if err != nil {
				return fmt.Errorf("error processing attestations at block %d: %w", block.Slot, err)
			}
			for _, valIdx := range attestingIndices {
				block.VotesIncluded += 1

				if epochParticipation[valIdx] == nil {
					epochParticipation[valIdx] = make([]bool, len(spec.ParticipatingFlagsWeight))
				}

				if slotInEpoch(slot, p.baseMetrics.CurrentState.Epoch) {
					p.baseMetrics.CurrentState.ValidatorAttestationIncluded[valIdx] = true
				}

				// we are only counting rewards at NextState
				attesterBaseReward := p.GetBaseReward(valIdx, p.baseMetrics.NextState.Validators[valIdx].EffectiveBalance, p.baseMetrics.NextState.TotalActiveBalance)
				new := false
				if participationFlags[spec.AttSourceFlagIndex] && !epochParticipation[valIdx][spec.AttSourceFlagIndex] { // source
					attReward += attesterBaseReward * spec.TimelySourceWeight
					epochParticipation[valIdx][spec.AttSourceFlagIndex] = true
					new = true
				}
				if participationFlags[spec.AttTargetFlagIndex] && !epochParticipation[valIdx][spec.AttTargetFlagIndex] { // target
					attReward += attesterBaseReward * spec.TimelyTargetWeight
					epochParticipation[valIdx][spec.AttTargetFlagIndex] = true
					new = true
				}
				if participationFlags[spec.AttHeadFlagIndex] && !epochParticipation[valIdx][spec.AttHeadFlagIndex] { // head
					attReward += attesterBaseReward * spec.TimelyHeadWeight
					epochParticipation[valIdx][spec.AttHeadFlagIndex] = true
					new = true
				}
				if new {
					block.NewVotesIncluded += 1
				}
			}

			// only process rewards for blocks in NextState
			if block.Slot >= phase0.Slot(p.baseMetrics.NextState.Epoch)*spec.SlotsPerEpoch {
				denominator := phase0.Gwei((spec.WeightDenominator - spec.ProposerWeight) * spec.WeightDenominator / spec.ProposerWeight)
				attReward = attReward / denominator

				p.baseMetrics.MaxBlockRewards[block.ProposerIndex] += attReward
				block.ManualReward += attReward
			}

		}

	}
	return nil
}

func (p *ElectraMetrics) ProcessInclusionDelays() error {
	for _, block := range append(p.baseMetrics.PrevState.Blocks, p.baseMetrics.CurrentState.Blocks...) {
		// we assume the blocks are in order asc
		for _, attestation := range block.ElectraAttestations {
			attSlot := attestation.Data.Slot
			// Calculate inclusion delays only for attestations corresponding to slots from the previous epoch
			attSlotNotInPrevEpoch := attSlot < phase0.Slot(p.baseMetrics.PrevState.Epoch)*spec.SlotsPerEpoch || attSlot >= phase0.Slot(p.baseMetrics.CurrentState.Epoch)*spec.SlotsPerEpoch
			if attSlotNotInPrevEpoch {
				continue
			}
			inclusionDelay := p.GetInclusionDelay(*attestation, *block)

			attestingIndices, err := p.GetAttestingIndices(*attestation)
			if err != nil {
				return fmt.Errorf("error processing inclusion delays at block %d: %w", block.Slot, err)
			}
			for _, valIdx := range attestingIndices {

				if p.baseMetrics.InclusionDelays[valIdx] == 0 {
					p.baseMetrics.InclusionDelays[valIdx] = inclusionDelay
				}
			}
		}
	}

	for valIdx, inclusionDelay := range p.baseMetrics.InclusionDelays {
		if inclusionDelay == 0 {
			p.baseMetrics.InclusionDelays[valIdx] = p.maxInclusionDelay(phase0.ValidatorIndex(valIdx)) + 1
		}
	}
	return nil
}

// Changed the attestation struct to electra.
func (p ElectraMetrics) GetInclusionDelay(attestation electra.Attestation, includedInBlock spec.AgnosticBlock) int {
	return int(includedInBlock.Slot - attestation.Data.Slot)
}

// Changed the attestation struct to electra.
func (p ElectraMetrics) getParticipationFlags(attestation electra.Attestation, includedInBlock spec.AgnosticBlock) [3]bool {
	var result [3]bool

	justifiedCheckpoint, err := p.GetJustifiedRootfromSlot(attestation.Data.Slot)
	if err != nil {
		log.Fatalf("error getting justified checkpoint: %s", err)
	}

	inclusionDelay := p.GetInclusionDelay(attestation, includedInBlock)

	targetRoot := p.baseMetrics.NextState.GetBlockRoot(attestation.Data.Target.Epoch)
	headRoot := p.baseMetrics.NextState.GetBlockRootAtSlot(attestation.Data.Slot)

	matchingSource := attestation.Data.Source.Root == justifiedCheckpoint
	matchingTarget := matchingSource && targetRoot == attestation.Data.Target.Root
	matchingHead := matchingTarget && attestation.Data.BeaconBlockRoot == headRoot &&
		p.payloadMatches(attestation, includedInBlock)

	// the attestation must be included maximum in the next epoch
	// the worst case scenario is an attestation to the slot 31, which gives a max inclusion delay of 32
	// the best case scenario is an attestation to the slot 0, which gives a max inclusion delay of 64
	// https://github.com/ethereum/consensus-specs/blob/dev/specs/deneb/beacon-chain.md#modified-get_attestation_participation_flag_indices
	includedInEpoch := phase0.Epoch(includedInBlock.Slot / spec.SlotsPerEpoch)
	attestationEpoch := phase0.Epoch(attestation.Data.Slot / spec.SlotsPerEpoch)
	targetInclusionOk := includedInEpoch-attestationEpoch <= 1

	if matchingSource && (inclusionDelay <= int(math.Sqrt(spec.SlotsPerEpoch))) {
		result[0] = true
	}
	if matchingTarget && targetInclusionOk {
		result[1] = true
	}
	if matchingHead && (inclusionDelay <= spec.MinInclusionDelay) {
		result[2] = true
	}

	return result
}

// payloadMatches is the Gloas (EIP-7732) payload constraint on the timely-head
// flag (get_attestation_participation_flag_indices): data.index carries the
// attester's view of payload availability, and it must match whether the
// parent of the including block had its payload applied. Always true before
// Gloas.
//
// The spec reads execution_payload_availability[parent_slot], where parent_slot
// is the slot of the including block's parent, not data.slot. Its note: "an
// attestation can only receive the flag if it attests to the parent block. The
// payload availability of the attested block is therefore tracked at
// parent_slot, even when data.slot is a skipped slot." Reading data.slot
// instead would find the bit of a skipped slot always clear and deny the head
// flag to every correct index-1 vote cast after a missed slot.
// https://github.com/ethereum/consensus-specs/blob/v1.7.0-beta.6/specs/gloas/beacon-chain.md#modified-get_attestation_participation_flag_indices
func (p ElectraMetrics) payloadMatches(attestation electra.Attestation, includedInBlock spec.AgnosticBlock) bool {
	if includedInBlock.PayloadBid == nil {
		return true
	}
	data := attestation.Data
	if p.isAttestationSameSlot(data) {
		return true
	}
	parent := p.findProposedBlock(includedInBlock.ParentRoot)
	if parent == nil {
		log.Warnf("parent %s of block %d not in the bundle, cannot check payload availability", includedInBlock.ParentRoot, includedInBlock.Slot)
		return true
	}
	// The spec value: the availability bit of the parent slot, set before the
	// attestations are processed. Fall back to the bid hash check, which sets
	// the same bit, if the state does not carry the vector.
	applied := includedInBlock.PayloadBid.ParentBlockHash == parent.ExecutionBlockHash()
	if len(p.baseMetrics.NextState.PayloadAvailability) > 0 {
		applied = p.baseMetrics.NextState.PayloadApplied(parent.Slot)
	}
	payloadIndex := phase0.CommitteeIndex(0)
	if applied {
		payloadIndex = 1
	}
	return data.Index == payloadIndex
}

// https://github.com/ethereum/consensus-specs/blob/v1.7.0-beta.6/specs/gloas/beacon-chain.md#new-is_attestation_same_slot
func (p ElectraMetrics) isAttestationSameSlot(data *phase0.AttestationData) bool {
	if data.Slot == 0 {
		return true
	}
	slotRoot := p.baseMetrics.NextState.GetBlockRootAtSlot(data.Slot)
	prevRoot := p.baseMetrics.NextState.GetBlockRootAtSlot(data.Slot - 1)
	return data.BeaconBlockRoot == slotRoot && data.BeaconBlockRoot != prevRoot
}

func (p ElectraMetrics) findProposedBlock(root phase0.Root) *spec.AgnosticBlock {
	for _, state := range []*spec.AgnosticState{p.baseMetrics.NextState, p.baseMetrics.CurrentState, p.baseMetrics.PrevState} {
		if state == nil {
			continue
		}
		for _, block := range state.Blocks {
			if block.Proposed && block.Root == root {
				return block
			}
		}
	}
	return nil
}

// // https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-process_pending_consolidations
func (p *ElectraMetrics) processPendingConsolidations() {
	p.processPendingConsolidationsFor(p.baseMetrics.NextState)
}

// processPendingConsolidationsFor walks a state's pending consolidation queue,
// accumulating the counters the epoch row reads. It is safe to call twice on
// the same state: the counters accumulate with += and append, so the flag makes
// the second call a no-op rather than a doubling.
func (p *ElectraMetrics) processPendingConsolidationsFor(s *spec.AgnosticState) {
	if s.PendingConsolidationsProcessed {
		return
	}

	nextEpoch := s.Epoch + 1

	for index, pendingConsolidation := range s.PendingConsolidations {
		sourceValidator := s.Validators[pendingConsolidation.SourceIndex]
		consolidationProcessed := &spec.ConsolidationProcessed{
			Epoch:              s.Epoch,
			Index:              uint64(index),
			SourceIndex:        pendingConsolidation.SourceIndex,
			TargetIndex:        pendingConsolidation.TargetIndex,
			ConsolidatedAmount: phase0.Gwei(0),
			Valid:              true,
		}

		if sourceValidator.Slashed {
			consolidationProcessed.Valid = false
			s.ConsolidationsProcessed = append(s.ConsolidationsProcessed, *consolidationProcessed)
			continue
		}
		if sourceValidator.WithdrawableEpoch > nextEpoch {
			break
		}

		sourceEffectiveBalance := min(s.Balances[pendingConsolidation.SourceIndex], sourceValidator.EffectiveBalance)
		consolidationProcessed.ConsolidatedAmount = sourceEffectiveBalance
		s.ConsolidatedAmounts[pendingConsolidation.TargetIndex] += sourceEffectiveBalance
		s.ConsolidationsProcessed = append(s.ConsolidationsProcessed, *consolidationProcessed)
		s.ConsolidationsProcessedAmount += sourceEffectiveBalance
	}

	s.PendingConsolidationsProcessed = true
}

// processConsolidationsForRewardCalculation replays the spec's process_pending_consolidations
// on currentState to identify consolidations processed at the CurrentState→NextState boundary.
// These affect NextState.Balances and must be subtracted from reward.
//
// Previous approach used numProcessed = len(currentState.PC) - len(nextState.PC), but this
// is unreliable because blocks can add new PendingConsolidation entries during the epoch,
// making the queue length difference != the number of consumed entries. This caused:
// - Missed consolidations (numProcessed ≤ 0) → inflated rewards
// - Over-counted consolidations (numProcessed too large) → negative rewards
//
// The correct approach is to replay the spec logic directly: iterate currentState.PendingConsolidations,
// skip slashed sources, break on non-withdrawable sources, and accumulate consolidated amounts.
// See: https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-process_pending_consolidations
func (p ElectraMetrics) processConsolidationsForRewardCalculation(currentState *spec.AgnosticState, nextState *spec.AgnosticState) {
	if currentState == nil {
		return
	}

	nextEpoch := currentState.Epoch + 1

	for _, pendingConsolidation := range currentState.PendingConsolidations {
		sourceValidator := currentState.Validators[pendingConsolidation.SourceIndex]

		if sourceValidator.Slashed {
			continue
		}
		if sourceValidator.WithdrawableEpoch > phase0.Epoch(nextEpoch) {
			break
		}

		sourceEffectiveBalance := min(currentState.Balances[pendingConsolidation.SourceIndex], sourceValidator.EffectiveBalance)
		currentState.ConsolidatedAmounts[pendingConsolidation.TargetIndex] += sourceEffectiveBalance
		currentState.ConsolidatedOutAmounts[pendingConsolidation.SourceIndex] += sourceEffectiveBalance
	}
}

// processExcessActiveBalanceRestructuring detects validators that switched from ETH1 (0x01)
// to compounding (0x02) withdrawal credentials during block processing. When this happens,
// the spec's switch_to_compounding_validator calls queue_excess_active_balance, which:
//   - Reduces balance by excess (balance - MIN_ACTIVATION_BALANCE)
//   - Creates a PendingDeposit(slot=0, amount=excess)
//
// The PendingDeposit is appended at the END of the queue, so it's almost never processed
// in the same epoch transition (MAX_PENDING_DEPOSITS_PER_EPOCH=16, queue is typically large).
// This means NextState.Balance reflects the decrease but NOT the re-deposit, causing
// EpochReward to report a large negative reward equal to the excess.
//
// We compensate by adding the excess to ConsolidatedOutAmounts, which EpochReward adds back.
// The corresponding slot=0 deposit will be subtracted at a later epoch when it's processed.
// See: https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-queue_excess_active_balance
func (p ElectraMetrics) processExcessActiveBalanceRestructuring(currentState *spec.AgnosticState, nextState *spec.AgnosticState) {
	if currentState == nil || nextState == nil {
		return
	}

	minLen := min(len(currentState.Validators), len(nextState.Validators))
	for i := 0; i < minLen; i++ {
		// Detect switch-to-compounding: withdrawal credentials changed from 0x01 to 0x02
		if currentState.Validators[i].WithdrawalCredentials[0] == spec.Eth1AddressWithdrawalPrefix &&
			nextState.Validators[i].WithdrawalCredentials[0] == spec.CompoundingWithdrawalPrefix {
			valIdx := phase0.ValidatorIndex(i)
			if currentState.Balances[valIdx] > phase0.Gwei(spec.MinActivationBalance) {
				excess := currentState.Balances[valIdx] - phase0.Gwei(spec.MinActivationBalance)
				currentState.ConsolidatedOutAmounts[valIdx] += excess
			}
		}
	}
}

// processDepositsForRewardCalculation replays the spec's process_pending_deposits
// on currentState to identify deposits processed at the CurrentState→NextState boundary.
// These affect NextState.Balances and must be subtracted from reward.
//
// Previous approach used numProcessed = len(currentState.PD) - len(nextState.PD), but this
// is unreliable because blocks can add new PendingDeposit entries during the epoch,
// making the queue length difference != the number of consumed entries. When numProcessed <= 0,
// the function returned early and no deposits were subtracted, inflating rewards.
//
// The correct approach is to replay the spec logic directly: iterate currentState.PendingDeposits,
// apply the same break/skip conditions (Eth1 bridge, finalized slot, max per epoch, churn limit,
// exiting validator postponement), and accumulate deposited amounts.
//
// Internal deposits from queue_excess_active_balance (slot == GENESIS_SLOT == 0) are skipped
// because they represent balance restructuring within the same epoch transition: balance is
// decreased by queue_excess_active_balance and increased back by process_pending_deposits,
// so they cancel out and should NOT be subtracted.
// See: https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-process_pending_deposits
func (p ElectraMetrics) processDepositsForRewardCalculation(currentState *spec.AgnosticState, nextState *spec.AgnosticState) {
	if currentState == nil || nextState == nil {
		return
	}

	nextEpoch := currentState.Epoch + 1
	// Use nextState's finalized checkpoint because process_justification_and_finalization
	// runs BEFORE process_pending_deposits in the same epoch transition, updating the checkpoint.
	finalizedSlot := spec.ComputeStartSlotAtEpoch(nextState.CurrentFinalizedCheckpoint.Epoch)
	availableForProcessing := currentState.DepositBalanceToConsume + phase0.Gwei(depositChurnLimit(currentState))
	processedAmount := phase0.Gwei(0)
	nextDepositIndex := uint64(0)

	validatorPubkeys := make(map[[48]byte]phase0.ValidatorIndex)
	for i, v := range currentState.Validators {
		validatorPubkeys[v.PublicKey] = phase0.ValidatorIndex(i)
	}

	for _, deposit := range currentState.PendingDeposits {
		// Do not process deposit requests if Eth1 bridge deposits are not yet applied.
		if deposit.Slot > 0 && currentState.Eth1DepositIndex < currentState.DepositRequestsStartIndex {
			break
		}

		// Check if deposit has been finalized, otherwise, stop processing.
		if deposit.Slot > finalizedSlot {
			break
		}

		// Check if number of processed deposits has not reached the limit.
		if nextDepositIndex >= spec.MaxPendingDepositsPerEpoch {
			break
		}

		validatorIdx, exists := validatorPubkeys[deposit.Pubkey]
		if exists {
			validator := currentState.Validators[validatorIdx]
			isValidatorExited := validator.ExitEpoch < phase0.Epoch(spec.FarFutureEpoch)
			isValidatorWithdrawn := validator.WithdrawableEpoch < nextEpoch

			if isValidatorExited && !isValidatorWithdrawn {
				// Validator is exiting, deposit is postponed (not applied).
				nextDepositIndex++
				continue
			}

			if !isValidatorWithdrawn {
				// Normal case: check if deposit fits in the churn limit.
				if processedAmount+deposit.Amount > availableForProcessing {
					break
				}
				processedAmount += deposit.Amount
			}
			// else: isValidatorWithdrawn - deposit applied without consuming churn

			// Deposit will be applied (increases validator balance).
			// Skip internal deposits (slot == GENESIS_SLOT == 0) from queue_excess_active_balance.
			currentState.DepositedAmounts[validatorIdx] += deposit.Amount
		} else {
			// New validator (pubkey not in current state): deposit creates a new validator.
			// No existing balance to adjust, but still consumes churn.
			if processedAmount+deposit.Amount > availableForProcessing {
				break
			}
			processedAmount += deposit.Amount
		}

		nextDepositIndex++
	}
}

// Equal to ProcessSlashings from phase0, but modified to use ElectraAttesterSlashings
func (p *ElectraMetrics) ProcessSlashings() {
	state := p.GetMetricsBase().NextState
	for _, block := range state.Blocks {
		whistleBlowerIdx := block.ProposerIndex // spec always contemplates whistleblower to be the block proposer
		blockWhistleBlowerReward := phase0.Gwei(0)
		blockProposerReward := phase0.Gwei(0)
		// Modified to use ElectraAttesterSlashings
		for _, attSlashing := range block.ElectraAttesterSlashings {
			slashedValidatorIdxs := spec.SlashingIntersection(attSlashing.Attestation1.AttestingIndices, attSlashing.Attestation2.AttestingIndices)
			for _, idx := range slashedValidatorIdxs {
				slashedValidator := p.GetMetricsBase().CurrentState.Validators[idx]
				valid := false
				if spec.IsSlashableValidator(slashedValidator, spec.EpochAtSlot(block.Slot)) {
					valid = true
					state.NewAttesterSlashings += 1
					slashedEffBalance := state.Validators[idx].EffectiveBalance
					wbr := slashedEffBalance / spec.WhistleBlowerRewardQuotient
					pr := wbr * spec.ProposerWeight / spec.WeightDenominator
					blockWhistleBlowerReward += wbr
					blockProposerReward += pr
				}
				state.Slashings = append(state.Slashings,
					spec.AgnosticSlashing{
						SlashedValidator: idx,
						SlashedBy:        block.ProposerIndex,
						SlashingReason:   spec.SlashingReasonAttesterSlashing,
						Slot:             block.Slot,
						Epoch:            spec.EpochAtSlot(block.Slot),
						Valid:            valid,
					})
			}
		}
		for _, proposerSlashing := range block.ProposerSlashings {
			slashedValidatorIdx := proposerSlashing.SignedHeader1.Message.ProposerIndex
			slashedValidator := p.GetMetricsBase().CurrentState.Validators[slashedValidatorIdx]
			valid := false
			if spec.IsSlashableValidator(slashedValidator, spec.EpochAtSlot(block.Slot)) {
				valid = true
				state.NewProposerSlashings += 1
				slashedEffBalance := state.Validators[slashedValidatorIdx].EffectiveBalance
				wbr := slashedEffBalance / spec.WhistleBlowerRewardQuotient
				pr := wbr * spec.ProposerWeight / spec.WeightDenominator
				blockWhistleBlowerReward += wbr
				blockProposerReward += pr
			}
			slashing := spec.AgnosticSlashing{
				SlashedValidator: slashedValidatorIdx,
				SlashedBy:        block.ProposerIndex,
				SlashingReason:   spec.SlashingReasonProposerSlashing,
				Slot:             block.Slot,
				Epoch:            spec.EpochAtSlot(block.Slot),
				Valid:            valid,
			}
			state.Slashings = append(state.Slashings, slashing)
		}

		p.baseMetrics.MaxSlashingRewards[block.ProposerIndex] += blockProposerReward
		p.baseMetrics.MaxSlashingRewards[whistleBlowerIdx] += blockWhistleBlowerReward - blockProposerReward

		block.ManualReward += blockWhistleBlowerReward
	}
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/electra/beacon-chain.md#new-process_pending_deposits
func (p *ElectraMetrics) processPendingDeposits() {
	p.processPendingDepositsFor(p.baseMetrics.NextState)
}

// processPendingDepositsFor walks a state's pending deposit queue, accumulating
// its deposit counters and rebuilding its list of processed deposits. What it
// derives depends only on the state passed in, so running it on a state that
// was re-downloaded reproduces the numbers the original accumulation reached.
//
// It is idempotent, and that is load-bearing rather than a nicety. The counters
// are accumulated with +=, not assigned, so a second run would double them, and
// the same state object legitimately reaches this function twice: once as
// NextState during its own epoch, and again as CurrentState an epoch later.
// Reprocessing adds more ways in - a dependency-triggered pass in
// AdvanceFinalized, a carried reprocess, a state retained in cache rather than
// re-downloaded. Guarding at one call site only protects that call site, so the
// guard lives here, where every path meets.
//
// RefreshBlocks clears the flag, because it zeroes the counters this sets.
func (p *ElectraMetrics) processPendingDepositsFor(state *spec.AgnosticState) {
	if state.PendingDepositsProcessed {
		return
	}

	nextEpoch := state.Epoch + 1
	availableForProcessing := state.DepositBalanceToConsume + phase0.Gwei(depositChurnLimit(state))
	processedAmount := phase0.Gwei(0)
	nextDepositIndex := uint64(0)
	finalizedSlot := spec.ComputeStartSlotAtEpoch(state.CurrentFinalizedCheckpoint.Epoch)
	processedDeposits := make([]spec.Deposit, 0)
	index := uint8(0)
	validatorPubkeys := make(map[[48]byte]phase0.ValidatorIndex)
	for i, v := range state.Validators {
		validatorPubkeys[v.PublicKey] = phase0.ValidatorIndex(i)
	}
	for _, deposit := range state.PendingDeposits {
		// Do not process deposit requests if Eth1 bridge deposits are not yet applied.
		if deposit.Slot > 0 &&
			state.Eth1DepositIndex < state.DepositRequestsStartIndex {
			break
		}

		// Check if deposit has been finalized, otherwise, stop processing.
		if deposit.Slot > finalizedSlot {
			break
		}

		// Check if number of processed deposits has not reached the limit, otherwise, stop processing.
		if nextDepositIndex >= spec.MaxPendingDepositsPerEpoch {
			break
		}

		// Read validator state
		isValidatorExited := false
		isValidatorWithdrawn := false
		validatorIdx, exists := validatorPubkeys[deposit.Pubkey]
		var validator *phase0.Validator
		if exists {
			validator = state.Validators[validatorIdx]
			isValidatorExited = validator.ExitEpoch < phase0.Epoch(spec.FarFutureEpoch)
			isValidatorWithdrawn = validator.WithdrawableEpoch < nextEpoch
		}
		processedDeposit := spec.Deposit{
			Slot:                  deposit.Slot,
			EpochProcessed:        state.Epoch,
			PublicKey:             deposit.Pubkey,
			WithdrawalCredentials: deposit.WithdrawalCredentials,
			Amount:                deposit.Amount,
			Signature:             deposit.Signature,
			Index:                 index,
		}
		nextDepositIndex++

		if isValidatorWithdrawn {
			// Deposited balance will never become active. Increase balance but do not consume churn
			processedDeposits = append(processedDeposits, processedDeposit)
		} else if isValidatorExited {
			// Validator is exiting, postpone the deposit until after withdrawable epoch
			continue
		} else {
			// Check if deposit fits in the churn, otherwise, do no more deposit processing in this epoch.
			if processedAmount+deposit.Amount > phase0.Gwei(availableForProcessing) {
				break
			}
			// Consume churn and apply deposit.
			processedAmount += deposit.Amount
			processedDeposits = append(processedDeposits, processedDeposit)
		}
		index++
		if exists { // Track deposited amounts per validator only if validator exists
			state.DepositedAmounts[validatorIdx] += deposit.Amount
		}
		state.DepositsNum += 1
		state.TotalDepositsAmount += deposit.Amount
	}
	state.DepositsProcessed = processedDeposits
	state.PendingDepositsProcessed = true
}

// applyGloasWithdrawals replaces nextState.Withdrawals (summed from the payloads
// of nextState's blocks) with what the consensus layer actually deducted between
// currentState and nextState, which is what the balance delta in EpochReward
// has to be corrected by.
//
// In Gloas a block B deducts its expected withdrawals W(B) in process_withdrawals
// only when its parent's payload was applied, and stores them in
// payload_expected_withdrawals. The payload built on B then has to carry W(B),
// but it may be withheld, revealed too late, or reorged to EMPTY, so the
// payloads seen in the epoch are not the deductions. Let D1..Dk be the blocks
// of the epoch whose parent was FULL (the ones that deducted). The payload
// applied at Dj is the parent's, which carries the previous deduction: W(D0)
// for D1, where D0 is the last deduction before the epoch (currentState's
// payload_expected_withdrawals), and W(Dj-1) for the rest. nextState's
// payload_expected_withdrawals is W(Dk). Therefore
//
//	deducted = sum(applied payload withdrawals) - currentState.pew + nextState.pew
//
// which only reads payloads the chain marks as applied. Pre-Gloas parents
// (the fork boundary) deducted under Fulu rules already and are left out, and
// a pre-Gloas currentState has no pew. Builder withdrawals are skipped: they
// leave the builder registry, not a validator balance. The parent of
// nextState's first block is looked up in prevState when currentState's whole
// epoch was missed.
// https://github.com/ethereum/consensus-specs/blob/v1.7.0-beta.6/specs/gloas/beacon-chain.md#modified-process_withdrawals
func applyGloasWithdrawals(prevState, currentState, nextState *spec.AgnosticState) {
	deducted := make([]int64, len(nextState.Validators))
	count := int64(0) // withdrawal entries, same telescoping as the amounts
	add := func(ws []*capella.Withdrawal, sign int64) {
		for _, w := range ws {
			if spec.IsBuilderWithdrawal(w) || int(w.ValidatorIndex) >= len(deducted) {
				continue
			}
			deducted[w.ValidatorIndex] += sign * int64(w.Amount)
			count += sign
		}
	}

	parent := spec.LastProposedBlock(currentState, prevState)
	for _, block := range nextState.Blocks {
		if !block.Proposed {
			continue
		}
		if parent != nil && parent.PayloadBid != nil && nextState.PayloadApplied(parent.Slot) {
			if !parent.PayloadRevealed {
				log.Errorf("slot %d: payload applied by the chain but not held, the withdrawals it carried are missing from epoch %d rewards", parent.Slot, nextState.Epoch)
			}
			add(parent.ExecutionPayload.Withdrawals, 1)
		}
		parent = block
	}
	if currentState.Version >= ethspec.DataVersionGloas {
		add(currentState.PayloadExpectedWithdrawals, -1)
	}
	add(nextState.PayloadExpectedWithdrawals, 1)

	nextState.Withdrawals = make([]phase0.Gwei, len(nextState.Validators))
	nextState.WithdrawalsNum = uint64(max(count, 0))
	nextState.TotalWithdrawalsAmount = 0
	for idx, amount := range deducted {
		if amount < 0 {
			log.Errorf("validator %d: negative withdrawal deduction %d at epoch %d, ignoring", idx, amount, nextState.Epoch)
			continue
		}
		if amount == 0 {
			continue
		}
		nextState.Withdrawals[idx] = phase0.Gwei(amount)
		nextState.TotalWithdrawalsAmount += phase0.Gwei(amount)
	}
}

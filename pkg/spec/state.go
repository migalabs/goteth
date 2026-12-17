package spec

import (
	"bytes"
	"fmt"
	"math"

	"github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/altair"
	"github.com/attestantio/go-eth2-client/spec/capella"
	"github.com/attestantio/go-eth2-client/spec/electra"
	"github.com/attestantio/go-eth2-client/spec/phase0"
)

// This Wrapper is meant to include all common objects across Ethereum Hard Fork Specs
type AgnosticState struct {
	Version                      spec.DataVersion
	GenesisTimestamp             uint64 // genesis timestamp
	StateRoot                    phase0.Root
	Epoch                        phase0.Epoch                 // Epoch of the state
	Slot                         phase0.Slot                  // Slot of the state
	Balances                     []phase0.Gwei                // balance of each validator
	Validators                   []*phase0.Validator          // list of validators
	TotalActiveBalance           phase0.Gwei                  // effective balance
	TotalActiveRealBalance       phase0.Gwei                  // real balance
	AttestingBalance             []phase0.Gwei                // one attesting balance per flag (of the previous epoch attestations)
	EpochStructs                 EpochDuties                  // structs about beacon committees, proposers and attestation
	PrevEpochCorrectFlags        [][]bool                     // one aray per flag
	PrevAttestations             []*phase0.PendingAttestation // array of attestations (currently only for Phase0)
	ValidatorAttestationIncluded []bool                       // one per validator, if the validator's attestation was included
	NumAttestations              int                          // number of attestations in the epoch
	NumActiveVals                uint                         // number of active validators in the epoch
	NumExitedVals                uint                         // number of exited validators in the epoch
	NumSlashedVals               uint                         // number of slashed validators in the epoch
	NumQueuedVals                uint                         // number of validators in the queue
	BlockRoots                   []phase0.Root                // array of block roots at this point (8192)
	MissedBlocks                 []phase0.Slot                // blocks missed in the epoch until this point
	SyncCommittee                altair.SyncCommittee         // list of pubkeys in the current sync committe
	Blocks                       []*AgnosticBlock             // list of blocks in the epoch
	Withdrawals                  []phase0.Gwei                // one position per validator
	WithdrawalsNum               uint64                       // number of withdrawals
	TotalWithdrawalsAmount       phase0.Gwei                  // total amount of withdrawals
	Deposits                     []phase0.Gwei                // one per validator index
	DepositsNum                  uint64                       // number of deposits
	TotalDepositsAmount          phase0.Gwei                  // total amount of deposits
	// PendingDepositsProcessed records whether the two counters above were
	// accumulated for this state object. They are filled while the state is
	// NextState and read one epoch later while it is CurrentState, so a state
	// that was re-downloaded or refreshed in between carries zeros that nothing
	// else recomputes (migalabs/goteth#287).
	PendingDepositsProcessed   bool
	CurrentJustifiedCheckpoint phase0.Checkpoint // the latest justified checkpoint
	CurrentFinalizedCheckpoint phase0.Checkpoint // the latest finalized checkpoint
	LatestBlockHeader          *phase0.BeaconBlockHeader
	SyncCommitteeParticipation uint64 // Tracks sync committee participation
	NewProposerSlashings       int    // number of new proposer slashings
	NewAttesterSlashings       int    // number of new attester slashings
	Slashings                  []AgnosticSlashing
	// Electra
	ConsolidationRequests         []ConsolidationRequest
	WithdrawalRequests            []WithdrawalRequest
	DepositRequests               []DepositRequest
	PendingConsolidations         []*electra.PendingConsolidation
	PendingPartialWithdrawals     []*electra.PendingPartialWithdrawal
	ConsolidationsProcessed       []ConsolidationProcessed
	ConsolidationsProcessedAmount phase0.Gwei // total amount of Gwei consolidated
	// PendingConsolidationsProcessed records whether ConsolidationsProcessed and
	// ConsolidationsProcessedAmount were accumulated for this state object. They
	// have the same lifecycle as the deposit counters above: filled while the
	// state is NextState, read an epoch later while it is CurrentState.
	PendingConsolidationsProcessed bool
	NewExitingValidators           []phase0.ValidatorIndex               // list of validators that are exiting due to consolidation/withdrawal requests, used for tracking errors of a validator trying to consolidate/withdraw twice on same epoch.
	ConsolidatedAmounts            map[phase0.ValidatorIndex]phase0.Gwei // map of validator index to consolidated amount (target receives)
	ConsolidatedOutAmounts         map[phase0.ValidatorIndex]phase0.Gwei // map of validator index to outgoing consolidated amount (source sends)
	PendingDeposits                []*electra.PendingDeposit
	DepositsProcessed              []Deposit
	DepositedAmounts               map[phase0.ValidatorIndex]phase0.Gwei // map of validator index to deposited amount (used for Electra Fork)
	DepositBalanceToConsume        phase0.Gwei                           // balance to consume for deposits, used for Electra Fork
	Eth1DepositIndex               uint64                                // index of the next deposit request to be processed, used for Electra Fork
	DepositRequestsStartIndex      uint64                                // index of the next deposit request to be processed, used for Electra Fork
	// Gloas (ePBS)
	PayloadAvailability        []uint8               // execution_payload_availability bitvector (bit = slot % SLOTS_PER_HISTORICAL_ROOT)
	PayloadExpectedWithdrawals []*capella.Withdrawal // withdrawals deducted by the last process_withdrawals, owed by the next applied payload
}

func GetCustomState(bstate spec.VersionedBeaconState, duties EpochDuties) (AgnosticState, error) {
	switch bstate.Version {

	case spec.DataVersionPhase0:
		return NewPhase0State(bstate, duties), nil

	case spec.DataVersionAltair:
		return NewAltairState(bstate, duties), nil

	case spec.DataVersionBellatrix:
		return NewBellatrixState(bstate, duties), nil

	case spec.DataVersionCapella:
		return NewCapellaState(bstate, duties), nil
	case spec.DataVersionDeneb:
		return NewDenebState(bstate, duties), nil
	case spec.DataVersionElectra:
		return NewElectraState(bstate, duties), nil
	case spec.DataVersionFulu:
		return NewFuluState(bstate, duties), nil
	case spec.DataVersionGloas:
		return NewGloasState(bstate, duties), nil
	default:
		return AgnosticState{}, fmt.Errorf("could not figure out the Beacon State Fork Version: %s", bstate.Version)
	}
}

// Initialize all necessary arrays and process anything standard
func (p *AgnosticState) Setup() error {
	if p.Validators == nil {
		return fmt.Errorf("validator list not provided, cannot create")
	}
	validatorsNum := len(p.Validators)
	if p.PrevAttestations == nil {
		p.PrevAttestations = make([]*phase0.PendingAttestation, 0)
	}
	p.ValidatorAttestationIncluded = make([]bool, validatorsNum)
	p.AttestingBalance = make([]phase0.Gwei, 3)
	p.PrevEpochCorrectFlags = make([][]bool, 3) // matrix of 3 x n_validators
	for i := range p.PrevEpochCorrectFlags {
		p.PrevEpochCorrectFlags[i] = make([]bool, validatorsNum)
	}
	p.GetValsStateNums()
	p.TotalActiveBalance = p.GetTotalActiveEffBalance()
	p.TotalActiveRealBalance = p.GetTotalActiveRealBalance()
	p.TrackMissingBlocks()
	p.Slashings = make([]AgnosticSlashing, 0)
	p.ConsolidationRequests = make([]ConsolidationRequest, 0)
	p.ConsolidationsProcessed = make([]ConsolidationProcessed, 0)
	p.NewExitingValidators = make([]phase0.ValidatorIndex, 0)
	p.ConsolidatedAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.ConsolidatedOutAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.DepositedAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
	return nil
}

func (p *AgnosticState) AddBlocks(blockList []*AgnosticBlock) {
	p.Blocks = blockList
	p.CalculateWithdrawals()
	p.CalculateDeposits()
	p.CalculateNumAttestations()
	p.CalculateSyncParticipation()
}

// RefreshBlocks replaces the state's block list and recalculates all derived
// fields. Unlike AddBlocks, it resets the accumulators first so that calling
// it on a state whose blocks were already set does not double-count values.
// This is needed after chain reorganisations where block objects in the cache
// have been replaced but states still hold pointers to the old blocks.
func (p *AgnosticState) RefreshBlocks(blockList []*AgnosticBlock) {
	p.WithdrawalsNum = 0
	p.TotalWithdrawalsAmount = 0
	p.DepositsNum = 0
	p.TotalDepositsAmount = 0
	// Reset the flag with the counters it describes. Leaving it set would let a
	// refreshed state claim numbers it no longer has, and nothing would
	// recompute them.
	p.PendingDepositsProcessed = false
	// DepositedAmounts accumulates per validator with +=, so it is one of the
	// accumulators this function promises to reset. Zeroing DepositsNum while
	// leaving this populated meant the next pass added a second time and the
	// per-validator amounts doubled, even though the scalar counters looked
	// right.
	p.DepositedAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
	// The consolidation counters have the same shape as the deposit ones: a
	// slice appended to and a total accumulated with +=, both read from
	// CurrentState by the epoch row. They were left populated here, so a
	// refreshed state kept the old entries and the next pass added to them.
	p.ConsolidationsProcessed = make([]ConsolidationProcessed, 0)
	p.ConsolidationsProcessedAmount = 0
	p.PendingConsolidationsProcessed = false
	p.ConsolidatedAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.ConsolidatedOutAmounts = make(map[phase0.ValidatorIndex]phase0.Gwei)
	p.NumAttestations = 0
	p.SyncCommitteeParticipation = 0
	p.AddBlocks(blockList)
}

func (p *AgnosticState) CalculateSyncParticipation() {
	for _, block := range p.Blocks {
		p.SyncCommitteeParticipation += block.SyncAggregate.SyncCommitteeBits.Count()
	}
}

func (p *AgnosticState) CalculateNumAttestations() {
	for _, block := range p.Blocks {
		if block.Attestations != nil {
			p.NumAttestations += len(block.Attestations)
		} else if block.ElectraAttestations != nil {
			p.NumAttestations += len(block.ElectraAttestations)
		}
	}
}

// Calculates the amount withdrawn per validator. Also calculates the total amount of withdrawn funds
func (p *AgnosticState) CalculateWithdrawals() {
	p.Withdrawals = make([]phase0.Gwei, len(p.Validators))
	for _, block := range p.Blocks {
		for _, withdrawal := range block.ExecutionPayload.Withdrawals {
			// Gloas builder withdrawals reuse the Withdrawal container with
			// BUILDER_INDEX_FLAG set on the index: they pay out of the builder
			// registry, not out of any validator balance.
			if IsBuilderWithdrawal(withdrawal) {
				continue
			}
			p.Withdrawals[withdrawal.ValidatorIndex] += withdrawal.Amount
			p.WithdrawalsNum += 1
			p.TotalWithdrawalsAmount += withdrawal.Amount
		}

	}
}

// Calculates the amount deposited per validator. Also calculates the total amount of deposited funds
func (p *AgnosticState) CalculateDeposits() {
	p.Deposits = make([]phase0.Gwei, len(p.Validators))
	for _, block := range p.Blocks {
		for _, deposit := range block.Deposits {
			for valIDx, validator := range p.Validators {
				if deposit.Data.PublicKey == validator.PublicKey {
					p.Deposits[valIDx] += deposit.Data.Amount
					p.DepositsNum += 1
					p.TotalDepositsAmount += deposit.Data.Amount
				}
			}
		}

	}
}

// the length of the valList = number of validators
// each position represents a valIdx
// if the item has a number > 0, count it
func (p AgnosticState) ValsEffectiveBalance(valList []phase0.Gwei) phase0.Gwei {

	resultBalance := phase0.Gwei(0)

	for valIdx, item := range valList { // loop over validators
		if item > 0 && valIdx < len(p.Validators) {
			resultBalance += p.Validators[valIdx].EffectiveBalance
		}
	}

	return resultBalance
}

func (p *AgnosticState) GetTotalActiveEffBalance() phase0.Gwei {

	val_array := make([]phase0.Gwei, len(p.Validators))
	for idx := range val_array {
		if IsActive(*p.Validators[idx], phase0.Epoch(p.Epoch)) {
			val_array[idx] += 1
		}
	}

	return p.ValsEffectiveBalance(val_array)
}

func (p *AgnosticState) GetValsStateNums() {
	result := p.GetValsPerStatus()
	p.NumActiveVals = uint(len(result[ACTIVE_STATUS]))
	p.NumExitedVals = uint(len(result[EXIT_STATUS]))
	p.NumSlashedVals = uint(len(result[SLASHED_STATUS]))
	p.NumQueuedVals = uint(len(result[QUEUE_STATUS]))
}

func (p *AgnosticState) GetCompoundingValsNum() uint64 {
	numCompoundingVals := uint64(0)
	for _, validator := range p.Validators {
		if uint8(validator.WithdrawalCredentials[0]) == CompoundingWithdrawalPrefix {
			numCompoundingVals += 1
		}
	}
	return numCompoundingVals
}

// Not effective balance, but balance
func (p AgnosticState) GetTotalActiveRealBalance() phase0.Gwei {
	totalBalance := phase0.Gwei(0)

	for idx := range p.Validators {
		if IsActive(*p.Validators[idx], phase0.Epoch(p.Epoch)) {
			totalBalance += p.Balances[idx]
		}

	}
	return totalBalance
}

func IsActive(validator phase0.Validator, epoch phase0.Epoch) bool {
	if validator.ActivationEpoch <= epoch &&
		epoch < validator.ExitEpoch {
		return true
	}
	return false
}

// We use blockroots to track missed blocks. When there is a missed block, the block root is repeated
func (p *AgnosticState) TrackMissingBlocks() {
	firstSlotOfEpoch := phase0.Slot(p.Epoch * SlotsPerEpoch)
	lastSlotOfEpoch := phase0.Slot(p.Epoch*SlotsPerEpoch + SlotsPerEpoch - 1)
	firstIndex := firstSlotOfEpoch % SlotsPerHistoricalRoot // first slot of the epoch
	lastIndex := lastSlotOfEpoch % SlotsPerHistoricalRoot   // last slot of the epoch
	p.MissedBlocks = make([]phase0.Slot, 0)

	for i := firstIndex; i < lastIndex; i++ {
		var previousItem phase0.Root
		if i == 0 {
			previousItem = p.BlockRoots[SlotsPerHistoricalRoot-1] // wrap around
		} else {
			previousItem = p.BlockRoots[i-1] // prevBlock, starting at previous slot of prevEpoch
		}
		item := p.BlockRoots[i]                        // currentBlock, starting at slot0 of the epoch
		res := bytes.Compare(previousItem[:], item[:]) // if equal, currentBlock was missed

		if res == 0 {
			// both consecutive roots were the same ==> missed block
			slot := i - firstIndex + phase0.Slot(p.Epoch*SlotsPerEpoch) // delta + start of the epoch
			p.MissedBlocks = append(p.MissedBlocks, slot)
		}
	}

	// Handle the last slot of the epoch separately since the block root of the last slot of the epoch is not included in the block roots list
	if p.LatestBlockHeader.Slot != lastSlotOfEpoch {
		p.MissedBlocks = append(p.MissedBlocks, lastSlotOfEpoch)
	}
}

func (p AgnosticState) GetValsPerStatus() [][]uint64 {
	result := make([][]uint64, NUMBER_OF_STATUS)

	for i := range result {
		result[i] = make([]uint64, 0)
	}

	for i := range p.Validators {
		status := p.GetValStatus(phase0.ValidatorIndex(i))
		result[status] = append(result[status], uint64(i))
	}

	return result
}

// Returns a list of missing flags for the corresponding valIdx
func (p AgnosticState) MissingFlags(valIdx phase0.ValidatorIndex) []bool {
	result := []bool{false, false, false}

	if int(valIdx) >= len(p.PrevEpochCorrectFlags[0]) {
		return result
	}

	if IsActive(*p.Validators[valIdx], phase0.Epoch(p.Epoch-1)) {
		for i, item := range p.PrevEpochCorrectFlags {
			if !item[valIdx] {
				// no missing flag
				result[i] = true
			}
		}
	}
	return result
}

// Argument: 0 for source, 1 for target and 2 for head
// Return the count of missing flag in the previous epoch participation / attestations
func (p AgnosticState) GetMissingFlagCount(flagIndex int) uint64 {
	result := uint64(0)
	for idx, item := range p.PrevEpochCorrectFlags[flagIndex] {
		// if validator was active and no correct flag
		if IsActive(*p.Validators[idx], phase0.Epoch(p.Epoch-1)) && !item {
			result += 1
		}
	}

	return result
}

func (p AgnosticState) GetValStatus(valIdx phase0.ValidatorIndex) ValidatorStatus {
	// if the validator index is not in the list, return QUEUE_STATUS. Goteth should be designed to avoid this situation
	// but by the way that the validator rewards are calculated, it is possible that the index is not in the list
	// since the rewards are calculated based on the next state.
	if int(valIdx) >= len(p.Validators) {
		return QUEUE_STATUS
	}

	if p.Validators[valIdx].Slashed {
		return SLASHED_STATUS
	}

	if p.Validators[valIdx].ExitEpoch <= phase0.Epoch(p.Epoch) {
		return EXIT_STATUS
	}

	if p.Validators[valIdx].ActivationEpoch <= phase0.Epoch(p.Epoch) {
		return ACTIVE_STATUS
	}

	return QUEUE_STATUS

}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/phase0/beacon-chain.md#get_block_root
func (p AgnosticState) GetBlockRoot(epoch phase0.Epoch) phase0.Root {

	firstSlotInEpoch := phase0.Slot(epoch * SlotsPerEpoch)

	return p.GetBlockRootAtSlot(firstSlotInEpoch)
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/phase0/beacon-chain.md#get_block_root_at_slot
func (p AgnosticState) GetBlockRootAtSlot(slot phase0.Slot) phase0.Root {

	return p.BlockRoots[slot%SlotsPerHistoricalRoot]
}

// https://github.com/ethereum/consensus-specs/blob/dev/specs/phase0/beacon-chain.md#get_block_root_at_slot
func (p AgnosticState) EmptyStateRoot() bool {

	return p.StateRoot == phase0.Root{}
}

// This Wrapper is meant to include all necessary data from the Phase0 Fork
func NewPhase0State(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {

	balances := make([]phase0.Gwei, 0)

	for _, item := range bstate.Phase0.Balances {
		balances = append(balances, phase0.Gwei(item))
	}

	phase0Obj := AgnosticState{

		Version:                    bstate.Version,
		Balances:                   balances,
		Validators:                 bstate.Phase0.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Phase0.Slot / SlotsPerEpoch),
		Slot:                       phase0.Slot(bstate.Phase0.Slot),
		BlockRoots:                 bstate.Phase0.BlockRoots,
		PrevAttestations:           bstate.Phase0.PreviousEpochAttestations,
		GenesisTimestamp:           bstate.Phase0.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Phase0.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Phase0.LatestBlockHeader,
	}

	phase0Obj.Setup()

	return phase0Obj

}

// This Wrapper is meant to include all necessary data from the Altair Fork
func NewAltairState(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {

	altairObj := AgnosticState{
		Version:                    bstate.Version,
		Balances:                   bstate.Altair.Balances,
		Validators:                 bstate.Altair.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Altair.Slot / SlotsPerEpoch),
		Slot:                       bstate.Altair.Slot,
		BlockRoots:                 bstate.Altair.BlockRoots,
		SyncCommittee:              *bstate.Altair.CurrentSyncCommittee,
		GenesisTimestamp:           bstate.Altair.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Altair.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Altair.LatestBlockHeader,
	}

	altairObj.Setup()

	ProcessAltairAttestations(&altairObj, bstate.Altair.PreviousEpochParticipation)

	return altairObj
}

func ProcessAltairAttestations(customState *AgnosticState, prevEpochParticipation []altair.ParticipationFlags) {
	// calculate attesting vals only once
	flags := []altair.ParticipationFlag{
		altair.TimelySourceFlagIndex,
		altair.TimelyTargetFlagIndex,
		altair.TimelyHeadFlagIndex}

	for participatingFlag := range flags {

		flag := altair.ParticipationFlags(math.Pow(2, float64(participatingFlag)))

		for valIndex, item := range prevEpochParticipation {
			// Here we have one item per validator
			// Item is a 3-bit string
			// each bit represents a flag

			if (item & flag) == flag {
				// The attestation has a timely flag, therefore we consider it correct flag
				customState.PrevEpochCorrectFlags[participatingFlag][valIndex] = true

				// we sum the attesting balance in the corresponding flag index
				customState.AttestingBalance[participatingFlag] += customState.Validators[valIndex].EffectiveBalance
			}
		}
	}
}

// This Wrapper is meant to include all necessary data from the Bellatrix Fork
func NewBellatrixState(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {

	bellatrixObj := AgnosticState{
		Version:                    bstate.Version,
		Balances:                   bstate.Bellatrix.Balances,
		Validators:                 bstate.Bellatrix.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Bellatrix.Slot / SlotsPerEpoch),
		Slot:                       bstate.Bellatrix.Slot,
		BlockRoots:                 bstate.Bellatrix.BlockRoots,
		SyncCommittee:              *bstate.Bellatrix.CurrentSyncCommittee,
		GenesisTimestamp:           bstate.Bellatrix.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Bellatrix.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Bellatrix.LatestBlockHeader,
	}

	bellatrixObj.Setup()

	ProcessAltairAttestations(&bellatrixObj, bstate.Bellatrix.PreviousEpochParticipation)

	return bellatrixObj
}

// This Wrapper is meant to include all necessary data from the Capella Fork
func NewCapellaState(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {

	capellaObj := AgnosticState{
		Version:                    bstate.Version,
		Balances:                   bstate.Capella.Balances,
		Validators:                 bstate.Capella.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Capella.Slot / SlotsPerEpoch),
		Slot:                       bstate.Capella.Slot,
		BlockRoots:                 bstate.Capella.BlockRoots,
		SyncCommittee:              *bstate.Capella.CurrentSyncCommittee,
		GenesisTimestamp:           bstate.Capella.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Capella.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Capella.LatestBlockHeader,
	}

	capellaObj.Setup()

	ProcessAltairAttestations(&capellaObj, bstate.Capella.PreviousEpochParticipation)

	return capellaObj
}

// This Wrapper is meant to include all necessary data from the Deneb Fork
func NewDenebState(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {

	denebObj := AgnosticState{
		Version:                    bstate.Version,
		Balances:                   bstate.Deneb.Balances,
		Validators:                 bstate.Deneb.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Deneb.Slot / SlotsPerEpoch),
		Slot:                       bstate.Deneb.Slot,
		BlockRoots:                 bstate.Deneb.BlockRoots,
		SyncCommittee:              *bstate.Deneb.CurrentSyncCommittee,
		GenesisTimestamp:           bstate.Deneb.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Deneb.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Deneb.LatestBlockHeader,
	}

	denebObj.Setup()

	ProcessAltairAttestations(&denebObj, bstate.Deneb.PreviousEpochParticipation)

	return denebObj
}

// This Wrapper is meant to include all necessary data from the Electra Fork
func NewElectraState(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {
	electraObj := AgnosticState{
		Version:                    bstate.Version,
		Balances:                   bstate.Electra.Balances,
		Validators:                 bstate.Electra.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Electra.Slot / SlotsPerEpoch),
		Slot:                       bstate.Electra.Slot,
		BlockRoots:                 bstate.Electra.BlockRoots,
		SyncCommittee:              *bstate.Electra.CurrentSyncCommittee,
		GenesisTimestamp:           bstate.Electra.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Electra.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Electra.LatestBlockHeader,
		PendingConsolidations:      bstate.Electra.PendingConsolidations,
		PendingPartialWithdrawals:  bstate.Electra.PendingPartialWithdrawals,
		DepositBalanceToConsume:    bstate.Electra.DepositBalanceToConsume,
		PendingDeposits:            bstate.Electra.PendingDeposits,
		CurrentFinalizedCheckpoint: *bstate.Electra.FinalizedCheckpoint,
		Eth1DepositIndex:           bstate.Electra.ETH1DepositIndex,
		DepositRequestsStartIndex:  bstate.Electra.DepositRequestsStartIndex,
	}

	electraObj.Setup()

	ProcessAltairAttestations(&electraObj, bstate.Electra.PreviousEpochParticipation)

	return electraObj
}

// This Wrapper is meant to include all necessary data from the Fulu Fork
func NewFuluState(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {
	fuluObj := AgnosticState{
		Version:                    bstate.Version,
		Balances:                   bstate.Fulu.Balances,
		Validators:                 bstate.Fulu.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Fulu.Slot / SlotsPerEpoch),
		Slot:                       bstate.Fulu.Slot,
		BlockRoots:                 bstate.Fulu.BlockRoots,
		SyncCommittee:              *bstate.Fulu.CurrentSyncCommittee,
		GenesisTimestamp:           bstate.Fulu.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Fulu.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Fulu.LatestBlockHeader,
		PendingConsolidations:      bstate.Fulu.PendingConsolidations,
		PendingPartialWithdrawals:  bstate.Fulu.PendingPartialWithdrawals,
		DepositBalanceToConsume:    bstate.Fulu.DepositBalanceToConsume,
		PendingDeposits:            bstate.Fulu.PendingDeposits,
		CurrentFinalizedCheckpoint: *bstate.Fulu.FinalizedCheckpoint,
		Eth1DepositIndex:           bstate.Fulu.ETH1DepositIndex,
		DepositRequestsStartIndex:  bstate.Fulu.DepositRequestsStartIndex,
	}

	fuluObj.Setup()

	ProcessAltairAttestations(&fuluObj, bstate.Fulu.PreviousEpochParticipation)

	return fuluObj
}

// This Wrapper is meant to include all necessary data from the Gloas Fork
func NewGloasState(bstate spec.VersionedBeaconState, duties EpochDuties) AgnosticState {
	gloasObj := AgnosticState{
		Version:                    bstate.Version,
		Balances:                   bstate.Gloas.Balances,
		Validators:                 bstate.Gloas.Validators,
		EpochStructs:               duties,
		Epoch:                      phase0.Epoch(bstate.Gloas.Slot / SlotsPerEpoch),
		Slot:                       bstate.Gloas.Slot,
		BlockRoots:                 bstate.Gloas.BlockRoots,
		SyncCommittee:              *bstate.Gloas.CurrentSyncCommittee,
		GenesisTimestamp:           bstate.Gloas.GenesisTime,
		CurrentJustifiedCheckpoint: *bstate.Gloas.CurrentJustifiedCheckpoint,
		LatestBlockHeader:          bstate.Gloas.LatestBlockHeader,
		PendingConsolidations:      bstate.Gloas.PendingConsolidations,
		PendingPartialWithdrawals:  bstate.Gloas.PendingPartialWithdrawals,
		DepositBalanceToConsume:    bstate.Gloas.DepositBalanceToConsume,
		PendingDeposits:            bstate.Gloas.PendingDeposits,
		CurrentFinalizedCheckpoint: *bstate.Gloas.FinalizedCheckpoint,
		Eth1DepositIndex:           bstate.Gloas.ETH1DepositIndex,
		DepositRequestsStartIndex:  bstate.Gloas.DepositRequestsStartIndex,
		PayloadAvailability:        bstate.Gloas.ExecutionPayloadAvailability,
		PayloadExpectedWithdrawals: bstate.Gloas.PayloadExpectedWithdrawals,
	}

	gloasObj.Setup()

	ProcessAltairAttestations(&gloasObj, bstate.Gloas.PreviousEpochParticipation)

	return gloasObj
}

// LastProposedBlock returns the last proposed block of the first state that
// has one, or nil. Called with (currentState, prevState) it finds the block the
// first block of nextState builds on, also when currentState's whole epoch was
// missed.
func LastProposedBlock(states ...*AgnosticState) *AgnosticBlock {
	for _, state := range states {
		if state == nil {
			continue
		}
		for i := len(state.Blocks) - 1; i >= 0; i-- {
			if state.Blocks[i] != nil && state.Blocks[i].Proposed {
				return state.Blocks[i]
			}
		}
	}
	return nil
}

// PayloadApplied reports whether the payload committed to at slot was applied
// by its canonical child (execution_payload_availability). Only meaningful on a
// Gloas state, for slots strictly before the state's last block.
func (p AgnosticState) PayloadApplied(slot phase0.Slot) bool {
	idx := uint64(slot) % SlotsPerHistoricalRoot
	if idx/8 >= uint64(len(p.PayloadAvailability)) {
		return false
	}
	return p.PayloadAvailability[idx/8]&(1<<(idx%8)) != 0
}

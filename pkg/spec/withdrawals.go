package spec

import (
	"github.com/attestantio/go-eth2-client/spec/bellatrix"
	"github.com/attestantio/go-eth2-client/spec/capella"
	"github.com/attestantio/go-eth2-client/spec/phase0"
)

type Withdrawal struct {
	Slot           phase0.Slot
	Index          capella.WithdrawalIndex
	ValidatorIndex phase0.ValidatorIndex
	Address        bellatrix.ExecutionAddress
	Amount         phase0.Gwei
}

func (f Withdrawal) Type() ModelType {
	return WithdrawalModel
}

// BuilderWithdrawal is a Gloas withdrawal paid out of the builder registry
// rather than out of a validator balance, stored in t_builder_withdrawals.
// Most are a builder paying the proposer the value of its bid.
type BuilderWithdrawal struct {
	Slot         phase0.Slot
	Index        capella.WithdrawalIndex
	BuilderIndex uint64 // the withdrawal's validator_index without BUILDER_INDEX_FLAG
	Address      bellatrix.ExecutionAddress
	Amount       phase0.Gwei
}

// BuilderIndexFlag marks a Gloas Withdrawal.ValidatorIndex as a BuilderIndex
// (BUILDER_INDEX_FLAG in the Gloas spec).
const BuilderIndexFlag = uint64(1) << 40

// BuilderIndexSelfBuild is BUILDER_INDEX_SELF_BUILD: the bid's builder index
// when the proposer built the payload itself.
const BuilderIndexSelfBuild = ^uint64(0)

// IsBuilderWithdrawal reports whether a withdrawal is paid by a Gloas builder
// rather than by a validator.
func IsBuilderWithdrawal(w *capella.Withdrawal) bool {
	return uint64(w.ValidatorIndex)&BuilderIndexFlag != 0
}

// SplitWithdrawals separates the withdrawals of a block's payload into
// validator and builder withdrawals.
func SplitWithdrawals(slot phase0.Slot, withdrawals []*capella.Withdrawal) ([]Withdrawal, []BuilderWithdrawal) {
	var validators []Withdrawal
	var builders []BuilderWithdrawal
	for _, w := range withdrawals {
		if w == nil {
			continue
		}
		if IsBuilderWithdrawal(w) {
			builders = append(builders, BuilderWithdrawal{
				Slot:         slot,
				Index:        w.Index,
				BuilderIndex: uint64(w.ValidatorIndex) &^ BuilderIndexFlag,
				Address:      w.Address,
				Amount:       w.Amount,
			})
			continue
		}
		validators = append(validators, Withdrawal{
			Slot:           slot,
			Index:          w.Index,
			ValidatorIndex: w.ValidatorIndex,
			Address:        w.Address,
			Amount:         w.Amount,
		})
	}
	return validators, builders
}

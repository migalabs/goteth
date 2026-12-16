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

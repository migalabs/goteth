package db

import (
	"github.com/ClickHouse/ch-go/proto"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

var (
	builderWithdrawalsTable       = "t_builder_withdrawals"
	insertBuilderWithdrawalsQuery = `
	INSERT INTO %s (
		f_slot,
		f_index,
		f_builder_index,
		f_address,
		f_amount)
		VALUES`

	deleteBuilderWithdrawalsQuery = `
		DELETE FROM %s
		WHERE f_slot = $1;`
)

func builderWithdrawalsInput(withdrawals []spec.BuilderWithdrawal) proto.Input {
	var (
		f_slot          proto.ColUInt64
		f_index         proto.ColUInt64
		f_builder_index proto.ColUInt64
		f_address       proto.ColStr
		f_amount        proto.ColUInt64
	)

	for _, withdrawal := range withdrawals {
		f_slot.Append(uint64(withdrawal.Slot))
		f_index.Append(uint64(withdrawal.Index))
		f_builder_index.Append(withdrawal.BuilderIndex)
		f_address.Append(withdrawal.Address.String())
		f_amount.Append(uint64(withdrawal.Amount))
	}

	return proto.Input{
		{Name: "f_slot", Data: f_slot},
		{Name: "f_index", Data: f_index},
		{Name: "f_builder_index", Data: f_builder_index},
		{Name: "f_address", Data: f_address},
		{Name: "f_amount", Data: f_amount},
	}
}

// PersistBuilderWithdrawals stores Gloas builder withdrawals in
// t_builder_withdrawals.
func (p *DBService) PersistBuilderWithdrawals(data []spec.BuilderWithdrawal) error {
	persistObj := PersistableObject[spec.BuilderWithdrawal]{
		input: builderWithdrawalsInput,
		table: builderWithdrawalsTable,
		query: insertBuilderWithdrawalsQuery,
	}

	for _, item := range data {
		persistObj.Append(item)
	}

	err := p.Persist(persistObj.ExportPersist())
	if err != nil {
		log.Errorf("error persisting builder withdrawals: %s", err.Error())
	}
	return err
}

// DeleteBuilderWithdrawals removes the builder withdrawals written for slot.
func (p *DBService) DeleteBuilderWithdrawals(slot phase0.Slot) error {
	return p.Delete(DeletableObject{
		query: deleteBuilderWithdrawalsQuery,
		table: builderWithdrawalsTable,
		args:  []any{slot},
	})
}

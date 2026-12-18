package db

import (
	"github.com/ClickHouse/ch-go/proto"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

var (
	executionPayloadBidsTable       = "t_execution_payload_bids"
	insertExecutionPayloadBidsQuery = `
	INSERT INTO %s (
		f_source,
		f_arrival_timestamp_ms,
		f_slot,
		f_builder_index,
		f_value,
		f_execution_payment,
		f_block_hash,
		f_parent_block_hash,
		f_parent_block_root,
		f_fee_recipient,
		f_gas_limit,
		f_num_blobs,
		f_execution_requests_root)
		VALUES`

	// Only the rows read from the block belong to it. Gossip rows record what
	// the node saw and stay when the block they lost to is reorged out.
	deleteBlockExecutionPayloadBidsQuery = `
		DELETE FROM %s
		WHERE f_slot = $1 AND f_source = 'block'
`
)

func executionPayloadBidsInput(bids []spec.ExecutionPayloadBidRecord) proto.Input {
	var (
		f_source                  = proto.NewLowCardinality[string](new(proto.ColStr))
		f_arrival_timestamp_ms    proto.ColUInt64
		f_slot                    proto.ColUInt64
		f_builder_index           proto.ColUInt64
		f_value                   proto.ColUInt64
		f_execution_payment       proto.ColUInt64
		f_block_hash              proto.ColStr
		f_parent_block_hash       proto.ColStr
		f_parent_block_root       proto.ColStr
		f_fee_recipient           proto.ColStr
		f_gas_limit               proto.ColUInt64
		f_num_blobs               proto.ColUInt16
		f_execution_requests_root proto.ColStr
	)

	for _, b := range bids {
		f_source.Append(b.Source)
		// A block record has no arrival time. The zero time.Time is year 1,
		// whose UnixMilli is negative and would wrap to a huge uint64.
		var arrival uint64
		if !b.Timestamp.IsZero() {
			arrival = uint64(b.Timestamp.UnixMilli())
		}
		f_arrival_timestamp_ms.Append(arrival)
		f_slot.Append(uint64(b.Bid.Slot))
		f_builder_index.Append(uint64(b.Bid.BuilderIndex))
		f_value.Append(uint64(b.Bid.Value))
		f_execution_payment.Append(uint64(b.Bid.ExecutionPayment))
		f_block_hash.Append(b.Bid.BlockHash.String())
		f_parent_block_hash.Append(b.Bid.ParentBlockHash.String())
		f_parent_block_root.Append(b.Bid.ParentBlockRoot.String())
		f_fee_recipient.Append(b.Bid.FeeRecipient.String())
		f_gas_limit.Append(b.Bid.GasLimit)
		f_num_blobs.Append(uint16(len(b.Bid.BlobKZGCommitments)))
		f_execution_requests_root.Append(b.Bid.ExecutionRequestsRoot.String())
	}

	return proto.Input{
		{Name: "f_source", Data: f_source},
		{Name: "f_arrival_timestamp_ms", Data: f_arrival_timestamp_ms},
		{Name: "f_slot", Data: f_slot},
		{Name: "f_builder_index", Data: f_builder_index},
		{Name: "f_value", Data: f_value},
		{Name: "f_execution_payment", Data: f_execution_payment},
		{Name: "f_block_hash", Data: f_block_hash},
		{Name: "f_parent_block_hash", Data: f_parent_block_hash},
		{Name: "f_parent_block_root", Data: f_parent_block_root},
		{Name: "f_fee_recipient", Data: f_fee_recipient},
		{Name: "f_gas_limit", Data: f_gas_limit},
		{Name: "f_num_blobs", Data: f_num_blobs},
		{Name: "f_execution_requests_root", Data: f_execution_requests_root},
	}
}

func (p *DBService) PersistExecutionPayloadBids(data []spec.ExecutionPayloadBidRecord) error {
	persistObj := PersistableObject[spec.ExecutionPayloadBidRecord]{
		input: executionPayloadBidsInput,
		table: executionPayloadBidsTable,
		query: insertExecutionPayloadBidsQuery,
	}

	for _, item := range data {
		persistObj.Append(item)
	}

	err := p.Persist(persistObj.ExportPersist())
	if err != nil {
		log.Errorf("error persisting execution payload bids: %s", err.Error())
	}
	return err
}

// DeleteBlockExecutionPayloadBids removes the winning bid read from the block
// at slot, so a reorg rewrite does not leave the orphaned block's winner
// beside the new one.
func (s *DBService) DeleteBlockExecutionPayloadBids(slot phase0.Slot) error {
	return s.Delete(DeletableObject{
		query: deleteBlockExecutionPayloadBidsQuery,
		table: executionPayloadBidsTable,
		args:  []any{slot},
	})
}

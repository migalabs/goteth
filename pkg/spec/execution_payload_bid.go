package spec

import (
	"math/big"
	"time"

	"github.com/attestantio/go-eth2-client/spec/gloas"
)

// Where a stored execution payload bid was seen.
const (
	// BidSourceGossip is a bid the beacon node accepted on the
	// execution_payload_bid topic (or through its API), winner or not.
	BidSourceGossip = "gossip"
	// BidSourceBlock is the bid a proposed block committed to, the winner of
	// its slot. Self-builds included.
	BidSourceBlock = "block"
)

// ExecutionPayloadBidRecord is one Gloas (ePBS, EIP-7732) execution payload
// bid to store in t_execution_payload_bids.
//
// Gossip records carry the local time the bid event arrived. Block records
// carry a zero Timestamp: they are read from the block, not observed, and the
// same bid may also have a gossip record of its own.
type ExecutionPayloadBidRecord struct {
	Source    string
	Timestamp time.Time
	Bid       gloas.ExecutionPayloadBid
}

// BidCommissionWei is what a Gloas bid commits to pay the proposer, in Wei:
// value, paid from the builder's balance through the builder pending
// payments, plus execution_payment, paid on the execution layer. A trusted
// builder may bid value 0 and pay only on the execution layer.
//
// It is the committed amount, not necessarily what was paid. The value is paid
// when the next block applies the payload, otherwise only if the payment
// reached its attestation quorum. The execution payment is a trusted payment
// on the execution layer that consensus never checks.
func BidCommissionWei(bid *gloas.ExecutionPayloadBid) *big.Int {
	if bid == nil {
		return new(big.Int)
	}
	gwei := new(big.Int).SetUint64(uint64(bid.Value))
	gwei.Add(gwei, new(big.Int).SetUint64(uint64(bid.ExecutionPayment)))
	return gwei.Mul(gwei, big.NewInt(1_000_000_000))
}

package spec

import (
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

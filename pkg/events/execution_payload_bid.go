package events

import (
	"time"

	eth2api "github.com/attestantio/go-eth2-client/api"
	apiv1 "github.com/attestantio/go-eth2-client/api/v1"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/migalabs/goteth/pkg/spec"
)

// SubscribeToExecutionPayloadBidEvents subscribes to the execution payload bids
// the beacon node accepts (Gloas, EIP-7732).
//
// The node emits one event per SignedExecutionPayloadBid that passes gossip
// validation on the execution_payload_bid topic, or that a builder submits to
// its API. Gossip forwards only the first bid of each builder for a slot and
// parent, and only when it beats the best bid already seen for them. It never
// carries a bid with a non-zero execution_payment, nor one for a proposer whose
// preferences the node has not seen. So what gets stored is at most one bid per
// builder, slot and parent, losers included, not every bid a builder signed.
// The winner of each block is stored separately, from the block.
//
// It reports whether it subscribed.
// Nothing is subscribed when the node's config does not schedule Gloas. A
// pre-Gloas node rejects the topic, and the client then retries the
// subscription every second forever, logging an error each time. When the spec
// cannot be read the subscription goes ahead anyway: a stream of reconnect
// errors is easier to notice than bids that silently stop being stored.
func (e *Events) SubscribeToExecutionPayloadBidEvents() bool {
	scheduled, err := e.cli.GloasForkScheduled()
	switch {
	case err != nil:
		log.Warnf("subscribing to execution_payload_bid events without knowing whether "+
			"the node schedules Gloas: %s", err)
	case !scheduled:
		log.Infof("the beacon node does not schedule Gloas: not subscribing to execution_payload_bid events")
		return false
	}

	err = e.cli.Api.Events(e.ctx, &eth2api.EventsOpts{
		Topics:  []string{"execution_payload_bid"},
		Handler: e.HandleExecutionPayloadBidEvent,
	})
	if err != nil {
		// Like the data column subscription: losing the bid stream must not
		// take the rest of the indexer down with it.
		log.Errorf("failed to subscribe to execution_payload_bid events, gossiped bids will not be recorded: %s", err)
		return false
	}
	log.Infof("subscribed to execution_payload_bid events")
	return true
}

func (e *Events) HandleExecutionPayloadBidEvent(event *apiv1.Event) {
	timestamp := time.Now()
	if event.Data == nil {
		return
	}
	signed, ok := event.Data.(*gloas.SignedExecutionPayloadBid)
	if !ok || signed == nil || signed.Message == nil {
		return
	}

	// Blocking while the indexer runs: the point of the table is that no bid
	// is missing, and this only holds up the bid stream's own reader, not the
	// head one. Not past shutdown, though: once the consumer has stopped
	// nothing drains the channel, and a send on a full one would never return.
	select {
	case e.ExecutionPayloadBidChan <- spec.ExecutionPayloadBidRecord{
		Source:    spec.BidSourceGossip,
		Timestamp: timestamp,
		Bid:       *signed.Message,
	}:
	case <-e.ctx.Done():
	}
}

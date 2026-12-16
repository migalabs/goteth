package events

import (
	"context"
	"testing"
	"time"

	apiv1 "github.com/attestantio/go-eth2-client/api/v1"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/spec"
)

func testEvents() Events {
	return NewEventsObj(context.Background(), nil)
}

// Builders bid in bursts near the end of a slot, and every one of those bids is
// a row the table exists for. With nobody reading yet they have to wait in the
// buffer, not be dropped, and each has to carry its own arrival time.
func TestBidEventsAreBufferedNotDropped(t *testing.T) {
	e := testEvents()
	const bids = 64

	sent := make(chan struct{})
	go func() {
		for i := 0; i < bids; i++ {
			e.HandleExecutionPayloadBidEvent(&apiv1.Event{
				Topic: "execution_payload_bid",
				Data: &gloas.SignedExecutionPayloadBid{Message: &gloas.ExecutionPayloadBid{
					Slot:         phase0.Slot(11642669),
					BuilderIndex: gloas.BuilderIndex(i % 2 * 12),
					Value:        phase0.Gwei(52924400 + i),
				}},
			})
		}
		close(sent)
	}()

	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatalf("sending %d bid events with no reader did not complete: the buffer "+
			"is too small for a burst of bids", bids)
	}

	if len(e.ExecutionPayloadBidChan) != bids {
		t.Fatalf("buffered %d of %d bid events", len(e.ExecutionPayloadBidChan), bids)
	}
	first := <-e.ExecutionPayloadBidChan
	if first.Timestamp.IsZero() {
		t.Error("the arrival timestamp was not stamped")
	}
	if first.Source != spec.BidSourceGossip {
		t.Errorf("source = %q, want %q", first.Source, spec.BidSourceGossip)
	}
	if first.Bid.Value != 52924400 || first.Bid.Slot != 11642669 {
		t.Errorf("first bid = slot %d value %d, want slot 11642669 value 52924400",
			first.Bid.Slot, first.Bid.Value)
	}
}

// A bid event without data, without a message, or with data of another type,
// is skipped rather than dereferenced: any of them would otherwise panic the
// SSE reader.
func TestABidWithoutAMessageIsSkipped(t *testing.T) {
	e := testEvents()
	for name, data := range map[string]any{
		"no data":      nil,
		"no message":   &gloas.SignedExecutionPayloadBid{},
		"nil pointer":  (*gloas.SignedExecutionPayloadBid)(nil),
		"another type": &apiv1.HeadEvent{Slot: 1},
	} {
		t.Run(name, func(t *testing.T) {
			e.HandleExecutionPayloadBidEvent(&apiv1.Event{Topic: "execution_payload_bid", Data: data})
			if n := len(e.ExecutionPayloadBidChan); n != 0 {
				t.Errorf("%d bid(s) queued from an event with no bid in it", n)
			}
		})
	}
}

// At shutdown the bid persister stops reading before the SSE stream is gone.
// A bid arriving then found the channel full and blocked forever, holding the
// client's event goroutine. Once the context is cancelled it is dropped.
func TestABidAfterShutdownDoesNotBlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e := NewEventsObj(ctx, nil)
	e.ExecutionPayloadBidChan = make(chan spec.ExecutionPayloadBidRecord) // nobody reads it
	cancel()

	returned := make(chan struct{})
	go func() {
		e.HandleExecutionPayloadBidEvent(&apiv1.Event{
			Topic: "execution_payload_bid",
			Data:  &gloas.SignedExecutionPayloadBid{Message: &gloas.ExecutionPayloadBid{Slot: 1}},
		})
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("the bid handler blocked after shutdown")
	}
}

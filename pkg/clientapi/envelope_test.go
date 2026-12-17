package clientapi

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	local_spec "github.com/migalabs/goteth/pkg/spec"
)

func fastEnvelopeRetries(t *testing.T) {
	t.Helper()
	saved := envelopeRetryInterval
	envelopeRetryInterval = time.Millisecond
	t.Cleanup(func() { envelopeRetryInterval = saved })
}

// fetchScript returns a fetch that plays the given results in order and then
// repeats the last one, and a counter of the calls made.
func fetchScript(results ...error) (func() (*gloas.ExecutionPayloadEnvelope, error), *int) {
	calls := 0
	return func() (*gloas.ExecutionPayloadEnvelope, error) {
		i := calls
		if i >= len(results) {
			i = len(results) - 1
		}
		calls++
		if results[i] == nil {
			return &gloas.ExecutionPayloadEnvelope{}, nil
		}
		return nil, results[i]
	}, &calls
}

// RecoverExecutionPayload runs inside epoch processing. It retried a whole
// near-head download, itself up to 9 tries, 9 times over: 81 requests and over
// 80 seconds per missing envelope. One budget of 404s is the bound now.
func TestFetchEnvelopeStopsAtTheNotFoundBudget(t *testing.T) {
	fastEnvelopeRetries(t)
	fetch, calls := fetchScript(apiError(http.StatusNotFound, "not found"))

	envelope, err := fetchEnvelope(context.Background(), 7, fetch, envelopeHeadAttempts, 3)
	if err != nil || envelope != nil {
		t.Fatalf("got (%v, %v), want (nil, nil): a 404 means not revealed", envelope, err)
	}
	if *calls != envelopeHeadAttempts {
		t.Errorf("%d requests, want %d", *calls, envelopeHeadAttempts)
	}
}

// Far from the head a 404 is final at once.
func TestFetchEnvelopeTakesOne404AsFinalAwayFromTheHead(t *testing.T) {
	fastEnvelopeRetries(t)
	fetch, calls := fetchScript(apiError(http.StatusNotFound, "not found"))

	if envelope, err := fetchEnvelope(context.Background(), 7, fetch, 1, 3); err != nil || envelope != nil {
		t.Fatalf("got (%v, %v), want (nil, nil)", envelope, err)
	}
	if *calls != 1 {
		t.Errorf("%d requests, want 1", *calls)
	}
}

// A transport error is not a 404: it is retried on its own budget and then
// returned, never turned into "not revealed".
func TestFetchEnvelopeReturnsTheTransportErrorAfterItsBudget(t *testing.T) {
	fastEnvelopeRetries(t)
	fetch, calls := fetchScript(transportError("7"))

	envelope, err := fetchEnvelope(context.Background(), 7, fetch, 1, 3)
	if err == nil || envelope != nil {
		t.Fatalf("got (%v, %v), want an error", envelope, err)
	}
	if *calls != 3 {
		t.Errorf("%d requests, want 3", *calls)
	}
}

func TestFetchEnvelopeReturnsAnEnvelopeRevealedAfterA404(t *testing.T) {
	fastEnvelopeRetries(t)
	fetch, calls := fetchScript(apiError(http.StatusNotFound, "not found"), nil)

	envelope, err := fetchEnvelope(context.Background(), 7, fetch, envelopeHeadAttempts, 3)
	if err != nil || envelope == nil {
		t.Fatalf("got (%v, %v), want the envelope", envelope, err)
	}
	if *calls != 2 {
		t.Errorf("%d requests, want 2", *calls)
	}
}

func gloasBlockForAttach() *local_spec.AgnosticBlock {
	return &local_spec.AgnosticBlock{
		Slot:       100,
		Proposed:   true,
		PayloadBid: &gloas.ExecutionPayloadBid{BlockHash: phase0.Hash32{0xaa}},
	}
}

// An envelope that could not be fetched left the payload timestamp at zero, so
// the block row said 1970. It gets the slot start, like a withheld one.
func TestAttachEnvelopeStampsTheSlotStartWhenTheFetchFailed(t *testing.T) {
	genesis := time.Unix(1742213400, 0)
	block := gloasBlockForAttach()
	fetchErr := errors.New("connection refused")

	err := attachEnvelope(block, nil, fetchErr, func() time.Time { return genesis })
	if !errors.Is(err, fetchErr) {
		t.Errorf("err = %v, want the fetch error", err)
	}
	if want := uint64(genesis.Unix()) + 100*local_spec.SlotSeconds; block.ExecutionPayload.Timestamp != want {
		t.Errorf("timestamp = %d, want the slot start %d", block.ExecutionPayload.Timestamp, want)
	}
	if block.PayloadRevealed {
		t.Error("a payload that was not fetched is marked revealed")
	}
	if !block.PayloadFetchFailed {
		t.Error("a failed fetch is not marked, so it would pass for a withheld payload")
	}
}

func TestAttachEnvelopeStampsTheSlotStartWhenWithheld(t *testing.T) {
	genesis := time.Unix(1742213400, 0)
	block := gloasBlockForAttach()

	if err := attachEnvelope(block, nil, nil, func() time.Time { return genesis }); err != nil {
		t.Fatalf("withheld payload returned an error: %s", err)
	}
	if want := uint64(genesis.Unix()) + 100*local_spec.SlotSeconds; block.ExecutionPayload.Timestamp != want {
		t.Errorf("timestamp = %d, want the slot start %d", block.ExecutionPayload.Timestamp, want)
	}
}

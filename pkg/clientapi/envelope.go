package clientapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/attestantio/go-eth2-client/api"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	local_spec "github.com/migalabs/goteth/pkg/spec"
)

var (
	// The head event fires when the beacon block is imported, which in Gloas is
	// before the builder reveals the payload (PAYLOAD_DUE_BPS, half a slot). A
	// 404 on a block at the chain head therefore usually means "not yet", so it
	// is retried for most of a slot before the payload is taken as withheld.
	envelopeRetryInterval = 1 * time.Second
	envelopeHeadAttempts  = 9
)

// requestExecutionPayloadEnvelope fetches the payload envelope committed to by a
// Gloas block. It returns (nil, nil) when the node still has no envelope for it
// after notFoundAttempts tries a second apart, which means the builder withheld
// the payload (an empty slot for the EL).
func (s *APIClient) requestExecutionPayloadEnvelope(block *local_spec.AgnosticBlock, notFoundAttempts int) (*gloas.ExecutionPayloadEnvelope, error) {
	blockID := fmt.Sprintf("%#x", block.Root)
	fetch := func() (*gloas.ExecutionPayloadEnvelope, error) {
		resp, err := s.Api.SignedExecutionPayloadEnvelope(s.ctx, &api.SignedExecutionPayloadEnvelopeOpts{
			Block: blockID,
		})
		if err != nil {
			return nil, err
		}
		if resp == nil || resp.Data == nil || resp.Data.Gloas == nil || resp.Data.Gloas.Message == nil {
			return nil, errEmptyEnvelope
		}
		return resp.Data.Gloas.Message, nil
	}
	return fetchEnvelope(s.ctx, block.Slot, fetch, notFoundAttempts, s.maxRetries)
}

var errEmptyEnvelope = errors.New("empty execution payload envelope response")

// fetchEnvelope calls fetch until it returns an envelope, a 404 for the
// notFoundAttempts-th time (nil, nil: not revealed), or any other error for
// the errAttempts-th time. Transport errors are retried on their own budget:
// giving up on one would persist a revealed payload as withheld.
func fetchEnvelope(ctx context.Context, slot phase0.Slot, fetch func() (*gloas.ExecutionPayloadEnvelope, error), notFoundAttempts, errAttempts int) (*gloas.ExecutionPayloadEnvelope, error) {
	if notFoundAttempts <= 0 {
		notFoundAttempts = 1
	}
	if errAttempts <= 0 {
		errAttempts = 1
	}
	notFound, failed := 0, 0
	for {
		envelope, err := fetch()
		if err == nil {
			return envelope, nil
		}
		if errors.Is(err, errEmptyEnvelope) {
			return nil, fmt.Errorf("%w for slot %d", err, slot)
		}
		if isNotFound(err) {
			notFound++
			if notFound >= notFoundAttempts {
				return nil, nil
			}
		} else {
			failed++
			if failed >= errAttempts {
				return nil, fmt.Errorf("could not retrieve execution payload envelope for slot %d: %w", slot, err)
			}
			log.Warnf("retrying execution payload envelope for slot %d (attempt %d): %s", slot, failed, err)
		}
		select {
		case <-time.After(envelopeRetryInterval):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// attachExecutionPayload fills a Gloas block's payload from its envelope.
// Pre-Gloas blocks already carry their payload and are left untouched.
//
// A block whose envelope is not attached, withheld or not fetched, keeps
// PayloadRevealed false, and the epoch's reconciliation recovers the payload
// if the chain applied it.
func (s *APIClient) attachExecutionPayload(block *local_spec.AgnosticBlock) error {
	if block.PayloadBid == nil {
		return nil
	}
	attempts := 1
	if s.isNearHead(block.Slot) {
		attempts = envelopeHeadAttempts
	}
	envelope, err := s.requestExecutionPayloadEnvelope(block, attempts)
	return attachEnvelope(block, envelope, err, s.genesisTime)
}

// attachEnvelope applies a fetched envelope to block. Without one, withheld
// (nil, nil) or not fetched (err), the block keeps no payload and takes the
// slot start as its timestamp, as the payload would have, rather than leave
// the row at 1970. The fetch error, if any, is returned.
func attachEnvelope(block *local_spec.AgnosticBlock, envelope *gloas.ExecutionPayloadEnvelope, err error, genesisTime func() time.Time) error {
	if err == nil && envelope != nil {
		err = block.ApplyExecutionPayloadEnvelope(envelope)
		if err == nil {
			return nil
		}
	}
	if genesis := genesisTime(); !genesis.IsZero() {
		block.ExecutionPayload.Timestamp = uint64(genesis.Unix()) + uint64(block.Slot)*local_spec.SlotSeconds
	}
	if err != nil {
		block.PayloadFetchFailed = true
		return err
	}
	log.Infof("execution payload for slot %d was not revealed (builder index %d)", block.Slot, block.PayloadBid.BuilderIndex)
	return nil
}

// isNearHead reports whether slot is the current or the previous wall-clock
// slot, the only case where a missing envelope may still be revealed.
func (s *APIClient) isNearHead(slot phase0.Slot) bool {
	genesis := s.genesisTime()
	if genesis.IsZero() {
		return true
	}
	elapsed := time.Since(genesis)
	if elapsed < 0 {
		return true
	}
	wallSlot := phase0.Slot(uint64(elapsed/time.Second) / local_spec.SlotSeconds)
	return slot+1 >= wallSlot
}

func (s *APIClient) genesisTime() time.Time {
	if cached := s.genesis.Load(); cached != nil {
		return *cached
	}
	genesis, err := s.Api.GenesisTime(s.ctx)
	if err != nil {
		log.Warnf("could not get genesis time: %s", err)
		return time.Time{}
	}
	s.genesis.Store(&genesis)
	return genesis
}

// RecoverExecutionPayload refetches the envelope of a Gloas block that the
// chain reports as applied but whose payload was not seen at download time.
// It runs inside epoch processing, which waits on it, so it makes one series
// of requests with the download budget: a second per 404 near the head, where
// the envelope may still be propagating, and one try anywhere else.
func (s *APIClient) RecoverExecutionPayload(block *local_spec.AgnosticBlock) error {
	attempts := 1
	if s.isNearHead(block.Slot) {
		attempts = envelopeHeadAttempts
	}
	envelope, err := s.requestExecutionPayloadEnvelope(block, attempts)
	if err != nil {
		return err
	}
	if envelope == nil {
		return fmt.Errorf("the chain applied the payload of slot %d but no node serves its envelope", block.Slot)
	}
	if err := block.ApplyExecutionPayloadEnvelope(envelope); err != nil {
		return err
	}
	// The download skipped the EL lookup for a payload it did not have.
	s.fillPayloadSize(block)
	return nil
}

package clientapi

import (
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
// Gloas block. It returns (nil, nil) when the node has no envelope for it,
// which means the builder withheld the payload (an empty slot for the EL).
func (s *APIClient) requestExecutionPayloadEnvelope(block *local_spec.AgnosticBlock) (*gloas.ExecutionPayloadEnvelope, error) {
	attempts := 1
	if s.isNearHead(block.Slot) {
		attempts = envelopeHeadAttempts
	}

	// Transport errors are retried on their own budget: giving up on one would
	// persist a revealed payload as withheld.
	errAttempts := s.maxRetries
	if errAttempts <= 0 {
		errAttempts = 1
	}

	blockID := fmt.Sprintf("%#x", block.Root)
	notFound, failed := 0, 0
	for {
		resp, err := s.Api.SignedExecutionPayloadEnvelope(s.ctx, &api.SignedExecutionPayloadEnvelopeOpts{
			Block: blockID,
		})
		if err == nil {
			if resp == nil || resp.Data == nil || resp.Data.Gloas == nil || resp.Data.Gloas.Message == nil {
				return nil, fmt.Errorf("empty execution payload envelope response for slot %d", block.Slot)
			}
			return resp.Data.Gloas.Message, nil
		}
		if isNotFound(err) {
			notFound++
			if notFound >= attempts {
				return nil, nil
			}
		} else {
			failed++
			if failed >= errAttempts {
				return nil, fmt.Errorf("could not retrieve execution payload envelope for slot %d: %w", block.Slot, err)
			}
			log.Warnf("retrying execution payload envelope for slot %d (attempt %d): %s", block.Slot, failed, err)
		}
		select {
		case <-time.After(envelopeRetryInterval):
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		}
	}
}

// attachExecutionPayload fills a Gloas block's payload from its envelope.
// Pre-Gloas blocks already carry their payload and are left untouched.
func (s *APIClient) attachExecutionPayload(block *local_spec.AgnosticBlock) error {
	if block.PayloadBid == nil {
		return nil
	}
	envelope, err := s.requestExecutionPayloadEnvelope(block)
	if err != nil {
		return err
	}
	if envelope == nil {
		log.Infof("execution payload for slot %d was not revealed (builder index %d)", block.Slot, block.PayloadBid.BuilderIndex)
		// No payload timestamp to read: use the slot start, as the payload would.
		if genesis := s.genesisTime(); !genesis.IsZero() {
			block.ExecutionPayload.Timestamp = uint64(genesis.Unix()) + uint64(block.Slot)*local_spec.SlotSeconds
		}
		return nil
	}
	return block.ApplyExecutionPayloadEnvelope(envelope)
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
// Unlike the download path it never gives up on a 404 after one try: the
// payload is known to exist.
func (s *APIClient) RecoverExecutionPayload(block *local_spec.AgnosticBlock) error {
	for attempt := 0; attempt < envelopeHeadAttempts; attempt++ {
		envelope, err := s.requestExecutionPayloadEnvelope(block)
		if err != nil {
			return err
		}
		if envelope != nil {
			return block.ApplyExecutionPayloadEnvelope(envelope)
		}
		select {
		case <-time.After(envelopeRetryInterval):
		case <-s.ctx.Done():
			return s.ctx.Err()
		}
	}
	return fmt.Errorf("the chain applied the payload of slot %d but no node serves its envelope", block.Slot)
}

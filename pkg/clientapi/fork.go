package clientapi

import (
	"fmt"
	"math"

	eth2api "github.com/attestantio/go-eth2-client/api"
	"github.com/attestantio/go-eth2-client/spec/phase0"
)

// farFutureEpoch is FAR_FUTURE_EPOCH, what a node's config reports for a fork
// that is not scheduled.
const farFutureEpoch = math.MaxUint64

// GloasForkScheduled reports whether the beacon node's config schedules the
// Gloas fork at a real epoch, past or future.
func (s *APIClient) GloasForkScheduled() (bool, error) {
	resp, err := s.Api.Spec(s.ctx, &eth2api.SpecOpts{})
	if err != nil {
		return false, fmt.Errorf("could not read the beacon node spec: %w", err)
	}
	if resp == nil || resp.Data == nil {
		return false, fmt.Errorf("the beacon node returned an empty spec")
	}
	return gloasScheduled(resp.Data), nil
}

// gloasScheduled reads GLOAS_FORK_EPOCH from a node's spec. A node that does
// not know the fork has no such key, and one that knows it but has it
// unscheduled reports FAR_FUTURE_EPOCH: neither is scheduled.
func gloasScheduled(spec map[string]any) bool {
	switch epoch := spec["GLOAS_FORK_EPOCH"].(type) {
	case uint64:
		return epoch != farFutureEpoch
	case phase0.Epoch:
		return uint64(epoch) != farFutureEpoch
	default:
		return false
	}
}

package clientapi

import (
	"math"
	"testing"

	"github.com/attestantio/go-eth2-client/spec/phase0"
)

// The bid subscription hangs on this answer. A false "scheduled" on a node
// without Gloas makes the client retry a rejected subscription every second
// forever, and a false "not scheduled" on a Gloas node silently stores no bids.
func TestGloasScheduled(t *testing.T) {
	for name, tc := range map[string]struct {
		spec map[string]any
		want bool
	}{
		// The value as go-eth2-client parses it: a plain uint64.
		"scheduled in the past":  {map[string]any{"GLOAS_FORK_EPOCH": uint64(272640)}, true},
		"scheduled at genesis":   {map[string]any{"GLOAS_FORK_EPOCH": uint64(0)}, true},
		"far future":             {map[string]any{"GLOAS_FORK_EPOCH": uint64(math.MaxUint64)}, false},
		"far future as an epoch": {map[string]any{"GLOAS_FORK_EPOCH": phase0.Epoch(math.MaxUint64)}, false},
		"scheduled as an epoch":  {map[string]any{"GLOAS_FORK_EPOCH": phase0.Epoch(10)}, true},
		"node without the key":   {map[string]any{"FULU_FORK_EPOCH": uint64(411392)}, false},
		"unexpected value type":  {map[string]any{"GLOAS_FORK_EPOCH": "soon"}, false},
		"empty spec":             {map[string]any{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := gloasScheduled(tc.spec); got != tc.want {
				t.Errorf("gloasScheduled(%v) = %v, want %v", tc.spec, got, tc.want)
			}
		})
	}
}

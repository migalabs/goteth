package analyzer

import (
	"sync"

	"github.com/attestantio/go-eth2-client/spec/phase0"
)

// slotLocks is a mutex per slot, for the code that reads or replaces the
// payload of a cached block and writes its rows: ProcessBlock, and the Gloas
// payload reconciliation that can recover or drop that payload afterwards.
//
// The processerBook cannot do this. Its keys count holders rather than exclude
// them, so a second Acquire of the same slot key goes straight through, and
// WaitUntilInactive only reports that nobody held the key at the moment it
// looked: ProcessBlock can start right after the wait returns and read the
// payload while it is being replaced.
//
// A slot's mutex exists only while someone holds or waits for it, so the map
// does not grow with the chain.
//
// Lock order: a holder may take a second slot's lock only for a higher slot
// (restoreCarriedRows, called with the dropped slot's lock held, takes the
// carrier's). Every other holder takes one lock at a time. Keep it that way:
// taking a lower slot while holding a higher one could deadlock.
type slotLocks struct {
	mu    sync.Mutex
	locks map[phase0.Slot]*slotLock
}

type slotLock struct {
	sync.Mutex
	refs int // holders plus waiters, guarded by slotLocks.mu
}

// lock blocks until the caller holds slot, and returns the function that
// releases it.
func (l *slotLocks) lock(slot phase0.Slot) (unlock func()) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = make(map[phase0.Slot]*slotLock)
	}
	sl, ok := l.locks[slot]
	if !ok {
		sl = &slotLock{}
		l.locks[slot] = sl
	}
	sl.refs++
	l.mu.Unlock()

	sl.Lock()
	return func() {
		sl.Unlock()
		l.mu.Lock()
		sl.refs--
		if sl.refs == 0 {
			delete(l.locks, slot)
		}
		l.mu.Unlock()
	}
}

// size is the number of slots with a holder or a waiter.
func (l *slotLocks) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.locks)
}

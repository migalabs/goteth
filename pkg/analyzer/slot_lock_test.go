package analyzer

import (
	"testing"
	"time"

	"github.com/attestantio/go-eth2-client/spec/phase0"
)

func TestSlotLockExcludesTheSameSlot(t *testing.T) {
	var locks slotLocks
	unlock := locks.lock(5)

	acquired := make(chan struct{})
	go func() {
		release := locks.lock(5)
		close(acquired)
		release()
	}()

	select {
	case <-acquired:
		t.Fatal("a second holder took slot 5 while the first still held it")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("the waiter did not get slot 5 after it was released")
	}
}

func TestSlotLockDoesNotBlockOtherSlots(t *testing.T) {
	var locks slotLocks
	unlock := locks.lock(5)
	defer unlock()

	done := make(chan struct{})
	go func() {
		locks.lock(6)()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("slot 6 waited for slot 5")
	}
}

// The map holds a mutex only while it is held or waited for, so it does not
// grow by one entry per slot the indexer ever processed.
func TestSlotLockForgetsReleasedSlots(t *testing.T) {
	var locks slotLocks
	for slot := 0; slot < 100; slot++ {
		locks.lock(phase0.Slot(slot))()
	}
	if n := locks.size(); n != 0 {
		t.Errorf("%d slots still tracked after every lock was released", n)
	}
}

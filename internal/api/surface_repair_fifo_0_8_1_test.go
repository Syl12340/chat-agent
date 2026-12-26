package api

import (
	"fmt"
	"testing"
)

func TestSurfaceRepairedEvictsOldestInsteadOfClearingAll(t *testing.T) {
	s := qqTestServer(t)
	for i := 0; i < 600; i++ {
		id := fmt.Sprintf("req-%04d", i)
		if already := s.markSurfaceRepair(id); already {
			t.Fatalf("markSurfaceRepair(%s) unexpectedly reported an earlier repair", id)
		}
	}
	// The newest entry is still remembered: a whole-table clear would have
	// forgotten it and let a second failure repair loop again.
	if already := s.markSurfaceRepair("req-0599"); !already {
		t.Fatal("newest repair entry was forgotten by eviction")
	}
	// The oldest entries were evicted one at a time, so it is new again.
	if already := s.markSurfaceRepair("req-0000"); already {
		t.Fatal("oldest repair entry was not evicted")
	}
	s.surfaceRepairMu.Lock()
	size := len(s.surfaceRepaired)
	s.surfaceRepairMu.Unlock()
	if size > 512 {
		t.Fatalf("surfaceRepaired grew to %d entries", size)
	}
}

package networkmonitor

import (
	"fmt"
	"testing"
)

func TestProcessIdentityCacheCachesAndEvictsExitedPIDs(t *testing.T) {
	cache := newProcessIdentityCache()
	lookups := 0
	lookup := func(pid uint32) [2]string {
		lookups++
		return [2]string{fmt.Sprintf("proc-%d-%d", pid, lookups), fmt.Sprintf("C:\\bin\\proc-%d.exe", pid)}
	}

	k10a := processCacheKey{pid: 10, createTime: 1000}
	k20a := processCacheKey{pid: 20, createTime: 2000}
	k20b := processCacheKey{pid: 20, createTime: 3000}

	// Snapshot 1: PIDs 10 and 20 active.
	active1 := map[processCacheKey]struct{}{}
	got10 := cache.resolve(k10a, active1, lookup)
	got20 := cache.resolve(k20a, active1, lookup)
	cache.evictExcept(active1)
	if lookups != 2 || got10[0] != "proc-10-1" || got20[0] != "proc-20-2" {
		t.Fatalf("unexpected first snapshot results: lookups=%d got10=%v got20=%v", lookups, got10, got20)
	}

	// Snapshot 2: PID 10 still active (cache hit), PID 20 recycled immediately with a NEW createTime!
	active2 := map[processCacheKey]struct{}{}
	got10Again := cache.resolve(k10a, active2, lookup)
	got20Recycled := cache.resolve(k20b, active2, lookup)
	cache.evictExcept(active2)
	if lookups != 3 {
		t.Fatalf("expected recycled PID 20 (new createTime) to trigger fresh lookup, got lookups=%d", lookups)
	}
	if got10Again[0] != "proc-10-1" || got20Recycled[0] != "proc-20-3" {
		t.Fatalf("unexpected recycled PID identity: got10=%v got20=%v", got10Again, got20Recycled)
	}

	// Snapshot 3: PID 20 exited and was evicted; reusing its old key requires fresh lookup.
	active3 := map[processCacheKey]struct{}{}
	cache.resolve(k10a, active3, lookup)
	cache.evictExcept(active3)
	active4 := map[processCacheKey]struct{}{}
	cache.resolve(k10a, active4, lookup)
	cache.resolve(k20a, active4, lookup)
	cache.evictExcept(active4)
	if lookups != 4 {
		t.Fatalf("expected evicted key to re-resolve, got lookups=%d", lookups)
	}
}

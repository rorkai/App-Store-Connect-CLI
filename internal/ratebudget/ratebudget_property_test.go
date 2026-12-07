package ratebudget

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"
)

func FuzzRateBudgetParse(f *testing.F) {
	f.Add("user-hour-lim:3600;user-hour-rem:3412;")
	f.Add("user-hour-rem:0;user-hour-lim:100")
	f.Add("user-hour-lim:-1;user-hour-rem:10")
	f.Add("garbage")
	f.Add("")

	f.Fuzz(func(t *testing.T, header string) {
		lim, rem, ok := Parse(header)
		if ok {
			if lim < 0 || rem < 0 {
				t.Fatalf("Parse(%q) returned negative values (%d, %d)", header, lim, rem)
			}
			canonical := fmt.Sprintf("user-hour-lim:%d;user-hour-rem:%d;", lim, rem)
			lim2, rem2, ok2 := Parse(canonical)
			if !ok2 || lim2 != lim || rem2 != rem {
				t.Fatalf("Parse(%q) round-trip failed: (%d, %d, %v) != (%d, %d, true)", canonical, lim2, rem2, ok2, lim, rem)
			}
		}
	})
}

func TestRateBudgetMonotonicConcurrencyProperties(t *testing.T) {
	t.Cleanup(SetDirForTest(t.TempDir()))
	previousWait := lockWait
	lockWait = time.Minute
	t.Cleanup(func() { lockWait = previousWait })

	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	const maxOffsetSec = 100

	var wg sync.WaitGroup
	for w := range 6 {
		wg.Add(1)
		go func(seed uint64) {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(seed, seed+17))
			for range 25 {
				offset := rng.IntN(maxOffsetSec)
				ts := base.Add(time.Duration(offset) * time.Second)
				hdr := fmt.Sprintf("user-hour-lim:3600;user-hour-rem:%d;", 3600-offset)
				_ = Record("SHAREDKEY", hdr, ts)
			}
		}(uint64(w + 1))
	}
	wg.Wait()

	newest := base.Add(time.Duration(maxOffsetSec+10) * time.Second)
	if err := Record("SHAREDKEY", "user-hour-lim:3600;user-hour-rem:77;", newest); err != nil {
		t.Fatalf("Record newest: %v", err)
	}
	if err := Record("SHAREDKEY", "user-hour-lim:3600;user-hour-rem:3599;", base); err != nil {
		t.Fatalf("Record stale: %v", err)
	}
	if err := Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	entries, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("Load len = %d, want 1 (%+v)", len(entries), entries)
	}
	if !entries[0].ObservedAt.Equal(newest) || entries[0].Remaining != 77 {
		t.Fatalf("monotonicity violated: got %+v, want remaining=77 at %s", entries[0], newest)
	}
}

package ratebudget

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRecordKeepsEveryKeyAndTheNewestObservation(t *testing.T) {
	t.Cleanup(SetDirForTest(t.TempDir()))
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			header := fmt.Sprintf("user-hour-lim:3600;user-hour-rem:%d;", 3000-i)
			if err := Record(fmt.Sprintf("KEY%02d", i), header, base); err != nil {
				t.Errorf("Record() error: %v", err)
			}
		})
	}
	wg.Wait()

	if err := Record("KEY00", "user-hour-lim:3600;user-hour-rem:10;", base.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := Record("KEY00", "user-hour-lim:3600;user-hour-rem:2999;", base); err != nil {
		t.Fatal(err)
	}
	if err := Record("", "user-hour-lim:3600;user-hour-rem:1;", base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	entries, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 20 {
		t.Fatalf("expected 20 keys after concurrent writers, got %d: %+v", len(entries), entries)
	}
	if got := entries[0]; got.KeyID != "KEY00" || got.Remaining != 10 || !got.ObservedAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("expected the newest KEY00 observation to win, got %+v", got)
	}
}

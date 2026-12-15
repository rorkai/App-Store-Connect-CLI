package ratebudget

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRecordKeepsEveryKeyAndTheNewestObservation(t *testing.T) {
	t.Cleanup(SetDirForTest(t.TempDir()))
	previousWait := lockWait
	lockWait = time.Minute
	t.Cleanup(func() { lockWait = previousWait })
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

	if err := Flush(); err != nil {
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

func TestBusyLockKeepsTheObservationForTheNextFlush(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		setup   func() error
		contend func() error
	}{
		{
			name:    "Record",
			setup:   func() error { return Record("KEY", "user-hour-lim:3600;user-hour-rem:2;", base) },
			contend: func() error { return Record("KEY", "user-hour-lim:3600;user-hour-rem:1;", base.Add(writeInterval)) },
		},
		{
			name:  "Flush",
			setup: func() error { return Record("KEY", "user-hour-lim:3600;user-hour-rem:2;", base) },
			contend: func() error {
				if err := Record("KEY", "user-hour-lim:3600;user-hour-rem:1;", base.Add(time.Second)); err != nil {
					return err
				}
				return Flush()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Cleanup(SetDirForTest(dir))
			previousWait := lockWait
			lockWait = 0
			t.Cleanup(func() { lockWait = previousWait })
			if err := tc.setup(); err != nil {
				t.Fatal(err)
			}

			holder, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			if ok, err := tryLock(holder); err != nil || !ok {
				t.Fatalf("tryLock() = %v, %v", ok, err)
			}
			if err := tc.contend(); !errors.Is(err, errLockBusy) {
				t.Fatalf("contended error = %v, want errLockBusy", err)
			}
			if err := unlock(holder); err != nil {
				t.Fatal(err)
			}

			entries, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Remaining == 1 {
					t.Fatalf("expected the contended observation to be held back, got %+v", entries)
				}
			}
			if err := Flush(); err != nil {
				t.Fatal(err)
			}
			if entries, err := Load(); err != nil || len(entries) != 1 || entries[0].Remaining != 1 {
				t.Fatalf("expected the next Flush to write the contended observation, got %+v, %v", entries, err)
			}
		})
	}
}

func TestRecordBuffersFirstObservationAndFlushesOnIntervalOrFlush(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(SetDirForTest(dir))
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	for i, remaining := range []int{100, 99, 98} {
		if err := Record("KEY", fmt.Sprintf("user-hour-lim:3600;user-hour-rem:%d;", remaining), base.Add(time.Duration(i)*time.Second/2)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, stateFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no disk write during initial writeInterval, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, lockFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no lock file during initial writeInterval, stat err = %v", err)
	}

	if err := Flush(); err != nil {
		t.Fatal(err)
	}
	entries, err := Load()
	if err != nil || len(entries) != 1 || entries[0].Remaining != 98 || !entries[0].ObservedAt.Equal(base.Add(time.Second)) {
		t.Fatalf("expected Flush to write the newest held-back observation, got %+v, %v", entries, err)
	}

	if err := Record("KEY", "user-hour-lim:3600;user-hour-rem:97;", base.Add(time.Second+writeInterval)); err != nil {
		t.Fatal(err)
	}
	entries, err = Load()
	if err != nil || len(entries) != 1 || entries[0].Remaining != 97 {
		t.Fatalf("expected Record after writeInterval to write synchronously, got %+v, %v", entries, err)
	}
}

func BenchmarkRecordHotPath(b *testing.B) {
	b.Cleanup(SetDirForTest(b.TempDir()))
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	for b.Loop() {
		if err := Record("KEY01", "user-hour-lim:3600;user-hour-rem:3412;", now); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRecordPersistsImmediatelyWhenBudgetExhausted(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(SetDirForTest(dir))
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if err := Record("KEY0", "user-hour-lim:3600;user-hour-rem:0;", now); err != nil {
		t.Fatal(err)
	}
	entries, err := Load()
	if err != nil || len(entries) != 1 || entries[0].Remaining != 0 {
		t.Fatalf("expected exhausted budget to persist immediately without Flush, got %+v, %v", entries, err)
	}
}

func TestParseRejectsNegativeValues(t *testing.T) {
	for _, header := range []string{"user-hour-lim:-1;user-hour-rem:10", "user-hour-lim:3600;user-hour-rem:-1"} {
		if _, _, ok := Parse(header); ok {
			t.Fatalf("Parse(%q) ok = true, want false", header)
		}
	}
}

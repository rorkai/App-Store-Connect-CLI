package shared

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunBounded(t *testing.T) {
	errFirst := errors.New("first failure")
	errSecond := errors.New("second failure")

	tests := []struct {
		name  string
		count int
		limit int
		// stop runs RunBoundedUntilError instead of RunBounded.
		stop bool
		// cancelAt cancels the shared context when this index starts.
		cancelAt int
		// fail maps an index to the error it returns.
		fail map[int]error

		wantPeak    int
		wantStarted []int
		wantErrs    []error
	}{
		{
			name:        "bounds in-flight calls and runs every index",
			count:       10,
			limit:       3,
			cancelAt:    -1,
			wantPeak:    3,
			wantStarted: []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
		},
		{
			name:        "limit above count runs everything at once",
			count:       3,
			limit:       8,
			cancelAt:    -1,
			wantPeak:    3,
			wantStarted: []int{0, 1, 2},
		},
		{
			name:        "limit one runs serially",
			count:       4,
			limit:       1,
			cancelAt:    -1,
			wantPeak:    1,
			wantStarted: []int{0, 1, 2, 3},
		},
		{
			name:        "no work",
			count:       0,
			limit:       4,
			cancelAt:    -1,
			wantStarted: []int{},
		},
		{
			name:        "continue on error runs every index",
			count:       6,
			limit:       2,
			cancelAt:    -1,
			fail:        map[int]error{1: errFirst, 4: errSecond},
			wantPeak:    2,
			wantStarted: []int{0, 1, 2, 3, 4, 5},
		},
		{
			// Index 1 fails first; index 0 is already running, finishes, and
			// its later failure still comes first in the joined error.
			name:        "stop on error lets started calls finish and starts nothing after",
			count:       6,
			limit:       2,
			stop:        true,
			cancelAt:    -1,
			fail:        map[int]error{0: errFirst, 1: errSecond},
			wantPeak:    2,
			wantStarted: []int{0, 1},
			wantErrs:    []error{errFirst, errSecond},
		},
		{
			name:        "stop on error when serial",
			count:       4,
			limit:       1,
			stop:        true,
			cancelAt:    -1,
			fail:        map[int]error{1: errFirst},
			wantPeak:    1,
			wantStarted: []int{0, 1},
			wantErrs:    []error{errFirst},
		},
		{
			name:        "cancellation reaches fn, which stops the run",
			count:       6,
			limit:       2,
			stop:        true,
			cancelAt:    2,
			wantPeak:    2,
			wantStarted: []int{0, 1, 2},
			wantErrs:    []error{context.Canceled},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				var mu sync.Mutex
				inFlight, peak := 0, 0
				started := []int{}
				finished := []int{}
				results := make([]int, test.count)

				call := func(index int) error {
					mu.Lock()
					started = append(started, index)
					inFlight++
					peak = max(peak, inFlight)
					mu.Unlock()
					if index == test.cancelAt {
						cancel()
					}
					// Later indices finish first, so completion order is the
					// reverse of start order within each wave.
					time.Sleep(time.Duration(test.count-index) * time.Second)
					mu.Lock()
					inFlight--
					finished = append(finished, index)
					mu.Unlock()
					results[index] = index * 10
					if err := test.fail[index]; err != nil {
						return err
					}
					return ctx.Err()
				}

				var err error
				if test.stop {
					err = RunBoundedUntilError(test.count, test.limit, call)
				} else {
					RunBounded(test.count, test.limit, func(index int) {
						if err := call(index); err != nil && test.fail[index] == nil {
							t.Errorf("index %d: unexpected error %v", index, err)
						}
					})
				}

				// Calls are dispatched in index order, but goroutines in the
				// same wave may begin in any order.
				slices.Sort(started)
				if !slices.Equal(started, test.wantStarted) {
					t.Fatalf("started = %v, want %v", started, test.wantStarted)
				}
				if len(finished) != len(started) {
					t.Fatalf("finished %v before returning, want every started index %v", finished, started)
				}
				if peak != test.wantPeak {
					t.Fatalf("peak in-flight = %d, want %d", peak, test.wantPeak)
				}
				for _, index := range started {
					if results[index] != index*10 {
						t.Fatalf("results = %v, want each started index stored at its own position", results)
					}
				}
				if test.limit > 1 && len(finished) > 1 && slices.IsSorted(finished) {
					t.Fatalf("finished = %v in index order, want inverted completion to exercise ordering", finished)
				}
				if len(test.wantErrs) == 0 {
					if err != nil {
						t.Fatalf("error = %v, want nil", err)
					}
					return
				}
				for _, want := range test.wantErrs {
					if !errors.Is(err, want) {
						t.Fatalf("error = %v, want it to include %v", err, want)
					}
				}
				if len(test.wantErrs) == 2 && err.Error() != test.wantErrs[0].Error()+"\n"+test.wantErrs[1].Error() {
					t.Fatalf("error = %q, want failures joined in index order", err)
				}
			})
		})
	}
}

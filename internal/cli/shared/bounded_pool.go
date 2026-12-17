package shared

import (
	"errors"
	"sync"
	"sync/atomic"
)

// RunBounded calls fn once for every index in [0, count), starting calls in
// index order with at most limit in flight, and returns after all finish.
// Callers store results by index, so output order never depends on completion
// order. A limit below 2 runs the calls in order on the calling goroutine.
// fn owns cancellation: every index is called even after a context ends.
func RunBounded(count, limit int, fn func(index int)) {
	_ = runBounded(count, limit, false, func(index int) error {
		fn(index)
		return nil
	})
}

// RunBoundedUntilError is RunBounded that starts no further index once a call
// has failed. Calls already started run to completion, and the returned error
// joins every failure in index order.
func RunBoundedUntilError(count, limit int, fn func(index int) error) error {
	return runBounded(count, limit, true, fn)
}

func runBounded(count, limit int, stopOnError bool, fn func(index int) error) error {
	errs := make([]error, count)
	if limit <= 1 || count <= 1 {
		for index := range count {
			if errs[index] = fn(index); errs[index] != nil && stopOnError {
				break
			}
		}
		return errors.Join(errs...)
	}

	var failed atomic.Bool
	slots := make(chan struct{}, limit)
	var workers sync.WaitGroup
	for index := range count {
		slots <- struct{}{}
		if stopOnError && failed.Load() {
			<-slots
			break
		}
		workers.Go(func() {
			defer func() { <-slots }()
			if errs[index] = fn(index); errs[index] != nil {
				failed.Store(true)
			}
		})
	}
	workers.Wait()
	return errors.Join(errs...)
}

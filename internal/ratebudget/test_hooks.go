package ratebudget

import "time"

// SetDirForTest replaces the directory that holds the state file. The
// returned function restores the previous value.
func SetDirForTest(dir string) func() {
	previous := stateDir
	stateDir = func() (string, error) { return dir, nil }
	resetThrottle()
	return func() {
		stateDir = previous
		resetThrottle()
	}
}

func resetThrottle() {
	throttle.Lock()
	throttle.written = map[string]time.Time{}
	throttle.pending = map[string]observation{}
	throttle.Unlock()
}

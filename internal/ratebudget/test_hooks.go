package ratebudget

// SetDirForTest replaces the directory that holds the state file. The
// returned function restores the previous value.
func SetDirForTest(dir string) func() {
	previous := stateDir
	stateDir = func() (string, error) { return dir, nil }
	return func() { stateDir = previous }
}

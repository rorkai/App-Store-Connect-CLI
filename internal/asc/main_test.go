package asc

import (
	"os"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ratebudget"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "asc-ratebudget-*")
	if err != nil {
		panic(err)
	}
	restore := ratebudget.SetDirForTest(dir)
	code := m.Run()
	restore()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

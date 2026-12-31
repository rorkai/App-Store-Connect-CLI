package shared

import (
	"context"
	"flag"
	"io"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
)

// 01250 must not become 680, on any command's integer flags.
func TestIntegerFlagsAreDecimal(t *testing.T) {
	for raw, want := range map[string]int{
		"1250": 1250, "0": 0, "00": 0, "08": 8, "05": 5, "-3": -3, "+4": 4,
		"01250": -1, "-010": -1, "0x10": -1, "0b1": -1, "0o7": -1, "1_000": -1, "0+01250": -1, "08_000": -1, "--5": -1, "ten": -1, "": -1,
	} {
		fs := flag.NewFlagSet("refund", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		amount := fs.Int("amount", 0, "")
		cents := fs.Int64("cents", 0, "")
		command := &ffcli.Command{Name: "refund", FlagSet: fs, Exec: func(context.Context, []string) error { return nil }}
		WrapCommandOutputValidation(command, DefaultDeps())
		err := command.ParseAndRun(context.Background(), []string{"--amount", raw, "--cents", raw})
		if want == -1 && err == nil || want != -1 && (err != nil || *amount != want || *cents != int64(want)) {
			t.Errorf("%q: amount=%d cents=%d err=%v, want %d (-1 is refused)", raw, *amount, *cents, err, want)
		}
	}
}

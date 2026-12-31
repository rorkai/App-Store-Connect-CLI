package shared

import (
	"context"
	"flag"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
)

func TestBuildAliasGivenABuildIDIsNotABlankBuildNumber(t *testing.T) {
	fs := flag.NewFlagSet("wait", flag.ContinueOnError)
	buildID := fs.String("build-id", "", "")
	fs.String("build-number", "", "")
	BindBuildFlagAlias(fs)
	command := &ffcli.Command{Name: "wait", FlagSet: fs, Exec: func(context.Context, []string) error { return nil }}
	WrapCommandOutputValidation(command, DefaultDeps())

	const id = "00000000-0000-0000-0000-000000000001"
	if err := command.ParseAndRun(context.Background(), []string{"--build", id}); err != nil || *buildID != id {
		t.Fatalf("err = %v, build ID = %q", err, *buildID)
	}
}

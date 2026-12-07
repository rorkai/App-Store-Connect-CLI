package cmd

import (
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
)

func TestResolveCommandAliasesProperties(t *testing.T) {
	t.Parallel()

	root := RootCommand("test")

	var canonicalPaths [][]string
	var walk func(c *ffcli.Command, prefix []string)
	walk = func(c *ffcli.Command, prefix []string) {
		for _, sub := range c.Subcommands {
			next := append(append([]string(nil), prefix...), sub.Name)
			canonicalPaths = append(canonicalPaths, next)
			walk(sub, next)
		}
	}
	walk(root, nil)

	if len(canonicalPaths) == 0 {
		t.Fatal("walked 0 subcommands")
	}

	rng := rand.New(rand.NewPCG(1401, 1402))
	for _, path := range canonicalPaths {
		got := resolveCommandAliases(root, path)
		if !reflect.DeepEqual(got, path) {
			t.Fatalf("canonical command %v was rewritten to %v", path, got)
		}
		if got2 := resolveCommandAliases(root, got); !reflect.DeepEqual(got2, got) {
			t.Fatalf("resolveCommandAliases not idempotent on %v: %v vs %v", path, got, got2)
		}
	}

	tail := []string{"--", "versions", "get", "--unknown-flag", "pos"}
	for range 50 {
		base := canonicalPaths[rng.IntN(len(canonicalPaths))]
		args := append(append([]string(nil), base...), tail...)
		got := resolveCommandAliases(root, args)
		if len(got) < len(tail) || !reflect.DeepEqual(got[len(got)-len(tail):], tail) {
			t.Fatalf("args after -- were mutated: in=%v out=%v", args, got)
		}
	}

	tokens := []string{"", "help", "apps", "builds", "get", "list", "--", "--help", "--profile", "dev", "unknown-cmd"}
	for range 100 {
		n := rng.IntN(8)
		args := make([]string, n)
		for i := range n {
			args[i] = tokens[rng.IntN(len(tokens))]
		}
		got := resolveCommandAliases(root, args)
		got2 := resolveCommandAliases(root, got)
		if !reflect.DeepEqual(got2, got) {
			t.Fatalf("resolveCommandAliases not idempotent on random args %v:\nfirst:  %v\nsecond: %v", args, got, got2)
		}
	}
}

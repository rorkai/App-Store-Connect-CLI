// Command extension is the asc extension the CLI tests in internal/cli/cmdtest install.
// Installed as asc-future, it answers the metadata handshake with schema 2.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "__asc-extension-metadata" {
		schema := 1
		if strings.HasPrefix(filepath.Base(os.Args[0]), "asc-future") {
			schema = 2
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"schemaVersion": schema, "name": "test", "version": "1.0.0", "shortHelp": "Test extension"})
		return
	}
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "ASC_") {
			env[key] = value
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"args": args, "env": env})
	if len(args) == 2 && args[0] == "exit" {
		code, _ := strconv.Atoi(args[1])
		os.Exit(code)
	}
}

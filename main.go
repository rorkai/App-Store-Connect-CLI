package main

import (
	"fmt"
	"net/http"
	"os"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	_ "github.com/rudrankriyam/App-Store-Connect-CLI/internal/sessionbus"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func versionInfoString() string {
	return fmt.Sprintf("%s (commit: %s, date: %s)", version, commit, date)
}

func run(args []string) int {
	if telemetry.RunMaintenanceWorkerIfRequested(args) {
		return cmd.ExitSuccess
	}
	// Web sessions, StoreKit and media downloads send through this transport or
	// a clone of it, so it is set up before any command runs.
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		asc.CheckConnectionHealth(transport)
	}
	return cmd.Run(args, versionInfoString())
}

func main() {
	os.Exit(run(os.Args[1:]))
}

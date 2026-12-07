package distribution

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestInspectionAndPreparationPropagateCancellation(t *testing.T) {
	path := writeIPA(t, map[string][]byte{"Payload/Demo.app/Info.plist": infoPlist(t, "com.example.demo")})
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := InspectIPAContext(ctx, file, info.Size(), InspectOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("InspectIPAContext() error = %v, want context.Canceled", err)
	}
	if _, err := PrepareIPAContext(ctx, file, info.Size(), PrepareOptions{Root: t.TempDir()}); !errors.Is(err, context.Canceled) {
		t.Fatalf("PrepareIPAContext() error = %v, want context.Canceled", err)
	}
}

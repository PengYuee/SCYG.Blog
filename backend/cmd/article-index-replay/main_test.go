package main

import (
	"context"
	"testing"
)

func TestReplayCommandRequiresExplicitConfig(t *testing.T) {
	for _, args := range [][]string{nil, {"extra"}, {"-config", "missing.yaml", "extra"}} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("accepted invalid arguments: %v", args)
		}
	}
}

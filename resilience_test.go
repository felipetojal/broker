package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWaitForRetriesUntilAvailable(t *testing.T) {
	calls := 0
	err := waitFor(context.Background(), "teste", func(context.Context) error {
		calls++
		if calls < 3 {
			return errors.New("fora do ar")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestWaitForStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := waitFor(ctx, "teste", func(context.Context) error { return errors.New("fora do ar") })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

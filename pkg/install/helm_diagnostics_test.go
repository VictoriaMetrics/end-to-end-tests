package install

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestHelmDiagnostics(t *testing.T) {
	var calls [][]string
	err := collectHelmDiagnostics(context.Background(), "monitoring", func(_ context.Context, args ...string) error {
		calls = append(calls, args)
		return errors.New("unavailable")
	})
	if err != nil {
		t.Fatalf("diagnostic errors must not replace install error: %v", err)
	}
	if len(calls) != 3 {
		t.Fatalf("got %d diagnostic commands; want 3", len(calls))
	}
	for _, args := range calls {
		if !reflect.DeepEqual(args[:2], []string{"-n", "monitoring"}) {
			t.Fatalf("wrong namespace: %v", args)
		}
	}
}

func TestHelmDiagnosticsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := collectHelmDiagnostics(ctx, "monitoring", func(context.Context, ...string) error {
		calls++
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("got err %v and %d calls; want canceled and no calls", err, calls)
	}
}

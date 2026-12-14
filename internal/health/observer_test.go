package health

import (
	"context"
	"errors"
	"testing"
)

// TestCheckerObserverReceivesAggregateStatus pins the readiness metric hook:
// every Check must report the aggregate ready/not_ready outcome exactly once so
// Prometheus can count probe results without parsing the JSON body.
func TestCheckerObserverReceivesAggregateStatus(t *testing.T) {
	var got []Status
	checker := NewChecker(
		Check{Name: "database", Critical: true, Check: func(context.Context) error { return nil }},
	)
	checker.SetObserver(func(status Status) { got = append(got, status) })
	if resp := checker.Check(context.Background()); resp.Status != StatusReady {
		t.Fatalf("check = %+v, want ready", resp)
	}

	checker = NewChecker(
		Check{Name: "database", Critical: true, Check: func(context.Context) error { return errors.New("down") }},
	)
	checker.SetObserver(func(status Status) { got = append(got, status) })
	if resp := checker.Check(context.Background()); resp.Status != StatusNotReady {
		t.Fatalf("check = %+v, want not_ready", resp)
	}

	want := []Status{StatusReady, StatusNotReady}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("observer statuses = %v, want %v", got, want)
	}
}

// TestCheckerObserverPanicDoesNotBreakReadiness keeps the "Check never panics"
// promise even if a metrics sink is misconfigured.
func TestCheckerObserverPanicDoesNotBreakReadiness(t *testing.T) {
	checker := NewChecker(
		Check{Name: "database", Critical: true, Check: func(context.Context) error { return nil }},
	)
	checker.SetObserver(func(Status) { panic("observer boom") })
	resp := checker.Check(context.Background())
	if resp.Status != StatusReady || len(resp.Checks) != 1 {
		t.Fatalf("check = %+v, want ready despite observer panic", resp)
	}

	// A nil observer (and a nil checker setter) must stay safe.
	checker.SetObserver(nil)
	checker.Check(context.Background())
	var nilChecker *Checker
	nilChecker.SetObserver(func(Status) {})
}

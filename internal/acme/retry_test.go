package acme

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	legoacme "github.com/go-acme/lego/v4/acme"
)

type fakeNetError struct{}

func (fakeNetError) Error() string   { return "temporary network failure" }
func (fakeNetError) Timeout() bool   { return true }
func (fakeNetError) Temporary() bool { return true }

func rateLimitedError() error {
	return &legoacme.RateLimitedError{ProblemDetails: &legoacme.ProblemDetails{
		Type:       legoacme.RateLimitedErr,
		HTTPStatus: 429,
	}}
}

func unauthorizedError() error {
	return &legoacme.ProblemDetails{
		Type:       "urn:ietf:params:acme:error:unauthorized",
		HTTPStatus: 403,
	}
}

type fakeACMEmetrics struct {
	mu        sync.Mutex
	attempts  []string
	fallbacks []string
}

func (f *fakeACMEmetrics) ObserveACMEAttempt(ca, result string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts = append(f.attempts, ca+"/"+result)
}

func (f *fakeACMEmetrics) ObserveACMFallback(from, to string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fallbacks = append(f.fallbacks, from+"->"+to)
}

func (f *fakeACMEmetrics) snapshot() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.attempts...), append([]string(nil), f.fallbacks...)
}

func TestRetryPolicyDefaultsAndCaps(t *testing.T) {
	policy := RetryPolicy{}.withDefaults()
	if policy.MaxAttempts != 1 {
		t.Fatalf("MaxAttempts = %d, want 1", policy.MaxAttempts)
	}
	if policy.InitialBackoff <= 0 || policy.MaxBackoff <= 0 {
		t.Fatalf("backoffs = %v/%v", policy.InitialBackoff, policy.MaxBackoff)
	}
	capped := RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Second, MaxBackoff: 5 * time.Second, Multiplier: 2}.withDefaults()
	if got := capped.delay(10, 0.5); got != 5*time.Second {
		t.Fatalf("delay = %v, want capped 5s", got)
	}
}

func TestErrorClassification(t *testing.T) {
	cases := []struct {
		name         string
		err          error
		wantRetry    bool
		wantFallback bool
	}{
		{"network", fakeNetError{}, true, true},
		{"rate limited", rateLimitedError(), false, true},
		{"unauthorized", unauthorizedError(), false, false},
		{"server error", &legoacme.ProblemDetails{HTTPStatus: 503}, true, true},
		{"bad nonce", &legoacme.NonceError{ProblemDetails: &legoacme.ProblemDetails{Type: legoacme.BadNonceErr, HTTPStatus: 400}}, true, true},
		{"canceled", context.Canceled, false, false},
		{"deadline", context.DeadlineExceeded, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryable(tc.err); got != tc.wantRetry {
				t.Fatalf("isRetryable = %v, want %v", got, tc.wantRetry)
			}
			if got := canFallback(tc.err); got != tc.wantFallback {
				t.Fatalf("canFallback = %v, want %v", got, tc.wantFallback)
			}
		})
	}
}

func TestFailoverRunnerRetriesTransientThenFallsBack(t *testing.T) {
	metrics := &fakeACMEmetrics{}
	runner := newFailoverRunner(
		RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond},
		BreakerConfig{},
		func() time.Time { return time.Unix(1_700_000_000, 0) },
		metrics,
	)
	var waits []time.Duration
	runner.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	calls := map[string]int{}
	result, used, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, func(_ context.Context, ca CAConfig) (*IssueResult, error) {
		calls[ca.Name]++
		if ca.Name == "primary" {
			return nil, fakeNetError{}
		}
		return &IssueResult{CAName: ca.Name}, nil
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if used.Name != "backup" || result.CAName != "backup" {
		t.Fatalf("used = %+v result = %+v", used, result)
	}
	if calls["primary"] != 2 {
		t.Fatalf("primary attempts = %d, want 2", calls["primary"])
	}
	if calls["backup"] != 1 {
		t.Fatalf("backup attempts = %d, want 1", calls["backup"])
	}
	if len(waits) != 1 {
		t.Fatalf("sleeps = %v, want 1", waits)
	}
	attempts, fallbacks := metrics.snapshot()
	if len(fallbacks) != 1 || fallbacks[0] != "primary->backup" {
		t.Fatalf("fallbacks = %v", fallbacks)
	}
	if len(attempts) != 3 || attempts[0] != "primary/retryable_error" || attempts[2] != "backup/success" {
		t.Fatalf("attempts = %v", attempts)
	}
}

func TestFailoverRunnerDoesNotFallbackOnPolicyError(t *testing.T) {
	runner := newFailoverRunner(RetryPolicy{MaxAttempts: 3}, BreakerConfig{}, nil, nil)
	runner.sleep = func(context.Context, time.Duration) error { return nil }
	calls := 0
	_, _, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, func(_ context.Context, ca CAConfig) (*IssueResult, error) {
		calls++
		if ca.Name == "backup" {
			t.Fatal("fallback CA should not be attempted for a policy error")
		}
		return nil, unauthorizedError()
	})
	if err == nil {
		t.Fatal("run returned nil error")
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1", calls)
	}
}

func TestFailoverRunnerPolicyErrorDoesNotTripBreaker(t *testing.T) {
	runner := newFailoverRunner(
		RetryPolicy{MaxAttempts: 1},
		BreakerConfig{FailureThreshold: 1, Cooldown: time.Hour},
		func() time.Time { return time.Unix(1_700_000_000, 0) },
		nil,
	)
	attempts := 0
	for i := 0; i < 2; i++ {
		_, _, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, func(_ context.Context, ca CAConfig) (*IssueResult, error) {
			attempts++
			return nil, unauthorizedError()
		})
		if err == nil {
			t.Fatal("run returned nil error")
		}
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2 (policy errors must not open the circuit)", attempts)
	}
}

func TestFailoverRunnerPolicyErrorReleasesHalfOpenProbe(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	runner := newFailoverRunner(
		RetryPolicy{MaxAttempts: 1},
		BreakerConfig{FailureThreshold: 1, Cooldown: time.Minute},
		func() time.Time { return now },
		nil,
	)
	// Trip the breaker with a CA-level failure.
	if _, _, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}}, func(context.Context, CAConfig) (*IssueResult, error) {
		return nil, fakeNetError{}
	}); err == nil {
		t.Fatal("expected failure")
	}
	// Before cooldown the circuit is open.
	if _, _, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}}, func(context.Context, CAConfig) (*IssueResult, error) {
		t.Fatal("attempt should be skipped while open")
		return nil, nil
	}); !errors.Is(err, ErrCAUnavailable) {
		t.Fatalf("error = %v, want ErrCAUnavailable", err)
	}
	// After cooldown the probe runs but fails with a policy error. That must
	// release the probe so the CA is not blocked forever.
	now = now.Add(2 * time.Minute)
	if _, _, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}}, func(context.Context, CAConfig) (*IssueResult, error) {
		return nil, unauthorizedError()
	}); err == nil {
		t.Fatal("expected policy error")
	}
	attempted := false
	if _, _, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}}, func(context.Context, CAConfig) (*IssueResult, error) {
		attempted = true
		return &IssueResult{}, nil
	}); err != nil {
		t.Fatalf("run after probe release: %v", err)
	}
	if !attempted {
		t.Fatal("CA was still blocked after a policy-error probe")
	}
}

func TestFailoverRunnerCircuitBreakerSkipsOpenCA(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clock := func() time.Time { return now }
	metrics := &fakeACMEmetrics{}
	runner := newFailoverRunner(
		RetryPolicy{MaxAttempts: 1},
		BreakerConfig{FailureThreshold: 1, Cooldown: time.Hour},
		clock,
		metrics,
	)
	calls := map[string]int{}
	attempt := func(_ context.Context, ca CAConfig) (*IssueResult, error) {
		calls[ca.Name]++
		if ca.Name == "primary" {
			return nil, fakeNetError{}
		}
		return &IssueResult{CAName: ca.Name}, nil
	}
	if _, used, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, attempt); err != nil || used.Name != "backup" {
		t.Fatalf("first run used=%+v err=%v", used, err)
	}
	if _, used, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, attempt); err != nil || used.Name != "backup" {
		t.Fatalf("second run used=%+v err=%v", used, err)
	}
	if calls["primary"] != 1 {
		t.Fatalf("primary attempts = %d, want 1 (open circuit)", calls["primary"])
	}
	// After the cooldown, one half-open probe is allowed again.
	now = now.Add(2 * time.Hour)
	if _, used, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, attempt); err != nil || used.Name != "backup" {
		t.Fatalf("probe run used=%+v err=%v", used, err)
	}
	if calls["primary"] != 2 {
		t.Fatalf("primary attempts = %d, want 2 after cooldown", calls["primary"])
	}
}

func TestCandidatesDeduplicateAndResolveFallbacks(t *testing.T) {
	issuer := &LegoIssuer{cfg: Config{CAs: []CAConfig{
		{Name: "primary", DirectoryURL: "https://primary.example/directory"},
		{Name: "backup", DirectoryURL: "https://backup.example/directory"},
	}, FallbackCAs: []string{"backup", "primary", "backup"}}}
	candidates, err := issuer.candidates(issuer.cfg.CAs[0])
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	if len(candidates) != 2 || candidates[0].Name != "primary" || candidates[1].Name != "backup" {
		t.Fatalf("candidates = %+v", candidates)
	}
}

func TestAccountForCAUsesConfiguredAccountIDs(t *testing.T) {
	store := NewMemoryAccountStore()
	backup := &StoredAccount{ID: "acct_backup", CAName: "backup", Email: "ops@example.com", PrivateKeyPEM: []byte("key")}
	if err := store.Save(context.Background(), backup); err != nil {
		t.Fatalf("Save: %v", err)
	}
	issuer := &LegoIssuer{
		cfg:        Config{CAs: []CAConfig{{Name: "primary"}, {Name: "backup"}}, Accounts: store, DefaultCA: "primary"},
		accounts:   store,
		accountIDs: map[string]string{"backup": "acct_backup"},
	}
	primary := &StoredAccount{ID: "acct_primary"}
	got, err := issuer.accountForCA(context.Background(), CAConfig{Name: "primary"}, "primary", primary)
	if err != nil || got != primary {
		t.Fatalf("primary account = %+v, %v", got, err)
	}
	got, err = issuer.accountForCA(context.Background(), CAConfig{Name: "backup"}, "primary", primary)
	if err != nil {
		t.Fatalf("backup account: %v", err)
	}
	if got.ID != "acct_backup" {
		t.Fatalf("backup account ID = %q", got.ID)
	}
}

func TestConfigValidateRejectsUnknownFallback(t *testing.T) {
	base := Config{CAs: []CAConfig{{Name: "primary", DirectoryURL: "https://primary.example/directory"}}}
	if err := (Config{
		CAs:         base.CAs,
		FallbackCAs: []string{"missing"},
	}).Validate(); err == nil {
		t.Fatal("Validate accepted an unknown fallback CA")
	}
	if err := (Config{
		CAs:         base.CAs,
		FallbackCAs: []string{"primary", "primary"},
	}).Validate(); err == nil {
		t.Fatal("Validate accepted a duplicate fallback CA")
	}
}

func TestIssueMissingAccountStillFailsFast(t *testing.T) {
	store := NewMemoryAccountStore()
	issuer := &LegoIssuer{
		cfg: Config{
			CAs:       []CAConfig{{Name: "test", DirectoryURL: "https://ca.example/directory", Email: "ops@example.com"}},
			DefaultCA: "test",
			Accounts:  store,
			Now:       time.Now,
			Retry:     RetryPolicy{MaxAttempts: 3},
		},
		accounts: store,
	}
	_, err := issuer.Issue(context.Background(), IssueRequest{AccountID: "acct_missing", Names: []string{"example.com"}})
	if !errors.Is(err, ErrNoAccount) {
		t.Fatalf("error = %v, want ErrNoAccount", err)
	}
}

// TestFailoverRunnerSuccessfulPrimaryHasNoFallbackMetric guards the
// CertwardenACMFallback alert against false positives: a normal issuance on the
// primary CA must not look like a degradation.
func TestFailoverRunnerSuccessfulPrimaryHasNoFallbackMetric(t *testing.T) {
	metrics := &fakeACMEmetrics{}
	runner := newFailoverRunner(RetryPolicy{MaxAttempts: 2}, BreakerConfig{}, nil, metrics)
	result, used, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, func(_ context.Context, ca CAConfig) (*IssueResult, error) {
		return &IssueResult{CAName: ca.Name}, nil
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if used.Name != "primary" || result.CAName != "primary" {
		t.Fatalf("used = %+v result = %+v", used, result)
	}
	attempts, fallbacks := metrics.snapshot()
	if len(fallbacks) != 0 {
		t.Fatalf("fallbacks = %v, want none", fallbacks)
	}
	if len(attempts) != 1 || attempts[0] != "primary/success" {
		t.Fatalf("attempts = %v, want only primary/success", attempts)
	}
}

// TestFailoverRunnerSameCAAfterRetryHasNoFallbackMetric covers a transient
// failure that succeeds on retry: this is still the primary CA, so it must not
// raise the fallback alert.
func TestFailoverRunnerSameCAAfterRetryHasNoFallbackMetric(t *testing.T) {
	metrics := &fakeACMEmetrics{}
	runner := newFailoverRunner(
		RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond},
		BreakerConfig{}, nil, metrics,
	)
	runner.sleep = func(context.Context, time.Duration) error { return nil }
	calls := 0
	_, used, err := runner.run(context.Background(), []CAConfig{{Name: "primary"}, {Name: "backup"}}, func(_ context.Context, ca CAConfig) (*IssueResult, error) {
		calls++
		if calls == 1 {
			return nil, fakeNetError{}
		}
		return &IssueResult{CAName: ca.Name}, nil
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if used.Name != "primary" {
		t.Fatalf("used = %s, want primary after retry", used.Name)
	}
	_, fallbacks := metrics.snapshot()
	if len(fallbacks) != 0 {
		t.Fatalf("fallbacks = %v, want none", fallbacks)
	}
}

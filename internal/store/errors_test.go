package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMapErr(t *testing.T) {
	if got := mapErr(nil); got != nil {
		t.Fatalf("mapErr(nil) = %v, want nil", got)
	}
	if err := mapErr(sql.ErrNoRows); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mapErr(ErrNoRows) = %v, want ErrNotFound", err)
	}
	for _, msg := range []string{"UNIQUE constraint failed: accounts.id", "PRIMARY KEY constraint failed: x"} {
		err := mapErr(errors.New(msg))
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("mapErr(%q) = %v, want ErrConflict", msg, err)
		}
		if !strings.Contains(err.Error(), msg) {
			t.Fatalf("mapErr(%q) lost driver detail: %v", msg, err)
		}
	}
	sentinel := errors.New("driver failure")
	if got := mapErr(sentinel); got != sentinel {
		t.Fatalf("mapErr passed through %v, want the original error", got)
	}
}

func TestInvalidfKeepsMessageAndClassifies(t *testing.T) {
	err := invalidf("store: account requires an id")
	if err.Error() != "store: account requires an id" {
		t.Fatalf("message = %q", err.Error())
	}
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("error = %v, want ErrInvalid", err)
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		t.Fatalf("validation error matched an unrelated sentinel: %v", err)
	}
}

func TestClosedStoreErrors(t *testing.T) {
	var s *SQLiteStore
	if err := s.Ping(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Ping error = %v, want ErrClosed", err)
	}
	if _, err := s.SchemaVersion(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("SchemaVersion error = %v, want ErrClosed", err)
	}
	if err := s.IntegrityCheck(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("IntegrityCheck error = %v, want ErrClosed", err)
	}
}

func TestCallerValidationUsesErrInvalid(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if err := s.CreateAccount(ctx, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateAccount(nil) = %v, want ErrInvalid", err)
	}
	if err := s.CreateRenewal(ctx, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRenewal(nil) = %v, want ErrInvalid", err)
	}
	if _, err := Open(""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open(\"\") = %v, want ErrInvalid", err)
	}
}

func TestTimeHelpers(t *testing.T) {
	now := time.Date(2026, 5, 4, 3, 2, 1, 123456789, time.UTC)
	encoded := formatTime(now)
	decoded, err := parseTime(encoded)
	if err != nil {
		t.Fatalf("parseTime: %v", err)
	}
	if !decoded.Equal(now) {
		t.Fatalf("round trip = %s, want %s", decoded, now)
	}
	if _, err := parseTime("not-a-time"); err == nil {
		t.Fatal("parseTime accepted an invalid timestamp")
	}

	if got := nullTime(nil); got != nil {
		t.Fatalf("nullTime(nil) = %v, want nil", got)
	}
	if got := nullTime(&now); got != encoded {
		t.Fatalf("nullTime(now) = %v, want %q", got, encoded)
	}
	if got, err := nullableTime(sql.NullString{}); err != nil || got != nil {
		t.Fatalf("nullableTime(invalid) = %v, %v", got, err)
	}
	if _, err := nullableTime(sql.NullString{String: "bad", Valid: true}); err == nil {
		t.Fatal("nullableTime accepted an invalid timestamp")
	}
}

func TestNewIDPrefixAndUniqueness(t *testing.T) {
	first := newID("cert_")
	second := newID("cert_")
	if !strings.HasPrefix(first, "cert_") || len(first) != len("cert_")+20 {
		t.Fatalf("newID = %q, want cert_ prefix and 10 random bytes", first)
	}
	if first == second {
		t.Fatalf("newID returned duplicate %q", first)
	}
}

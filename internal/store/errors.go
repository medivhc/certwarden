package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Errors returned by Store implementations.
var (
	ErrNotFound = errors.New("store: not found")
	ErrConflict = errors.New("store: conflict")

	// ErrInvalid classifies caller input that Store rejects before it reaches
	// SQLite. It lets callers distinguish programming/validation errors from
	// database failures without matching error text.
	ErrInvalid = errors.New("store: invalid input")

	// ErrClosed is returned by operations on a store that has no live database
	// handle.
	ErrClosed = errors.New("store: database is not open")

	// ErrEnrollNameMismatch reports that the enrollment request named a
	// different agent than the one bound to the one-time token. The token is
	// deliberately left unused so an agent_name typo does not strand the agent.
	ErrEnrollNameMismatch = errors.New("store: enroll token name mismatch")
)

// invalidError keeps the historical "store: ..." message while still
// unwrapping to ErrInvalid.
type invalidError struct {
	msg string
}

func (e *invalidError) Error() string { return e.msg }

func (e *invalidError) Unwrap() error { return ErrInvalid }

func invalidf(format string, args ...any) error {
	return &invalidError{msg: fmt.Sprintf(format, args...)}
}

// mapErr translates driver errors into the store's stable sentinels.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	msg := err.Error()
	if strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "PRIMARY KEY constraint failed") {
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	return err
}

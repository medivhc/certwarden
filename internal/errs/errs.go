// Package errs contains sentinel errors shared by certwarden packages.
package errs

import "errors"

// ErrNotImplemented marks skeleton methods that will be implemented by a
// later work package. Callers should treat it as a programming error rather
// than a recoverable runtime condition.
var ErrNotImplemented = errors.New("certwarden: not implemented")

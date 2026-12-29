// Package core defines the mandatory, dependency-light contracts for
// driving coding agents through a uniform Go API.
package core

import (
	"errors"
	"fmt"
	"strings"
)

// ErrorKind classifies a structured SDK error.
type ErrorKind string

const (
	KindNativeRejection ErrorKind = "native_rejection"
	KindNativeFailure   ErrorKind = "native_failure"
	KindAuthRequired    ErrorKind = "auth_required"
	KindTimeout         ErrorKind = "timeout"
	KindUnavailable     ErrorKind = "unavailable"
	KindInternal        ErrorKind = "internal"
)

// Error implements the error interface so ErrorKind values can be used
// directly with errors.Is.
func (k ErrorKind) Error() string {
	return string(k)
}

// Error is the lossless structured error returned across SDK boundaries.
type Error struct {
	Kind        ErrorKind
	Operation   string
	Driver      string
	Written     bool
	Unavailable string
	Cause       error
}

// Error returns a human-readable diagnostic while preserving all fields.
func (e *Error) Error() string {
	if e == nil {
		return "<nil error>"
	}

	var b strings.Builder
	if e.Driver != "" {
		b.WriteString(e.Driver)
		b.WriteString(": ")
	}
	if e.Operation != "" {
		b.WriteString(e.Operation)
		b.WriteString(": ")
	}
	kind := e.Kind
	if kind == "" {
		kind = KindInternal
	}
	b.WriteString(string(kind))
	if e.Written {
		b.WriteString(" [written=true]")
	}
	if e.Unavailable != "" {
		b.WriteString(" [unavailable=")
		b.WriteString(e.Unavailable)
		b.WriteString("]")
	}
	if e.Cause != nil {
		b.WriteString(": ")
		b.WriteString(e.Cause.Error())
	}
	return b.String()
}

// Unwrap returns the underlying cause for errors.Is and errors.As chains.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is matches structured error kinds and delegates to the cause chain.
func (e *Error) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	switch t := target.(type) {
	case ErrorKind:
		return e.Kind == t
	case *ErrorKind:
		return t != nil && e.Kind == *t
	}
	if other, ok := target.(*Error); ok && other != nil {
		if e.Kind != other.Kind {
			return false
		}
		if other.Driver != "" && e.Driver != other.Driver {
			return false
		}
		if other.Operation != "" && e.Operation != other.Operation {
			return false
		}
		return true
	}
	if e.Cause != nil && e.Cause != e {
		return errors.Is(e.Cause, target)
	}
	return false
}

// Sentinel errors spanning the public SDK error contract.
var (
	ErrUnsupported            = errors.New("unsupported")
	ErrAuthenticationRequired = errors.New("authentication required")
	ErrSessionBusy            = errors.New("session busy")
	ErrSessionNotFound        = errors.New("session not found")
	ErrSessionArchived        = errors.New("session archived")
	ErrTurnNotActive          = errors.New("turn not active")
	ErrTurnStopped            = errors.New("turn stopped")
	ErrRequestConflict        = errors.New("request conflict")
	ErrInvalidCursor          = errors.New("invalid cursor")
	ErrDriverClosed           = errors.New("driver closed")
	ErrDriverNotStarted       = errors.New("driver not started")
)

// Unsupported builds the canonical explicit-unsupported rejection error.
func Unsupported(driver, operation string) error {
	return &Error{
		Kind:      KindNativeRejection,
		Driver:    driver,
		Operation: operation,
		Cause:     ErrUnsupported,
	}
}

// WrapError builds a structured error around cause. A nil cause is preserved.
func WrapError(cause error, kind ErrorKind, driver, operation string) *Error {
	return &Error{
		Kind:      kind,
		Driver:    driver,
		Operation: operation,
		Cause:     cause,
	}
}

// WithWritten records whether a failed operation may have written bytes to the
// underlying transport.
func (e *Error) WithWritten(written bool) *Error {
	if e == nil {
		return nil
	}
	e.Written = written
	return e
}

// WithUnavailable records the native surface that is currently unavailable.
func (e *Error) WithUnavailable(name string) *Error {
	if e == nil {
		return nil
	}
	e.Unavailable = name
	return e
}

func (e *Error) GoString() string {
	if e == nil {
		return "(*core.Error)(nil)"
	}
	return fmt.Sprintf("&core.Error{Kind:%q, Operation:%q, Driver:%q, Written:%t, Cause:%v}",
		e.Kind, e.Operation, e.Driver, e.Written, e.Cause)
}

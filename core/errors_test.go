package core

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestErrorKindImplementsError(t *testing.T) {
	var err error = KindTimeout
	if err.Error() != "timeout" {
		t.Fatalf("unexpected kind string: %q", err.Error())
	}
}

func TestUnsupported(t *testing.T) {
	err := Unsupported("demo", "Send")
	if err == nil {
		t.Fatal("expected non-nil error")
	}
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported match, got %v", err)
	}
	if !errors.Is(err, KindNativeRejection) {
		t.Fatalf("expected KindNativeRejection match, got %v", err)
	}
	var structured *Error
	if !errors.As(err, &structured) {
		t.Fatalf("expected *Error, got %T", err)
	}
	if structured.Driver != "demo" || structured.Operation != "Send" {
		t.Fatalf("unexpected structured error: %+v", structured)
	}
	if structured.Kind != KindNativeRejection {
		t.Fatalf("unexpected kind: %s", structured.Kind)
	}
	if !strings.Contains(err.Error(), "demo") || !strings.Contains(err.Error(), "Send") {
		t.Fatalf("diagnostic missing context: %q", err.Error())
	}
}

func TestWrapErrorChain(t *testing.T) {
	cause := fmt.Errorf("transport failed: %w", ErrSessionBusy)
	err := WrapError(cause, KindNativeFailure, "demo", "CreateSession").WithWritten(true).WithUnavailable("native-session")
	if !errors.Is(err, KindNativeFailure) {
		t.Fatal("expected kind match")
	}
	if !errors.Is(err, ErrSessionBusy) {
		t.Fatal("expected sentinel in cause chain")
	}
	var structured *Error
	if !errors.As(error(err), &structured) {
		t.Fatal("expected *Error via errors.As")
	}
	if !structured.Written || structured.Unavailable != "native-session" {
		t.Fatalf("metadata not preserved: %+v", structured)
	}
	if !strings.Contains(err.Error(), "written=true") {
		t.Fatalf("written flag missing from diagnostic: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "unavailable=native-session") {
		t.Fatalf("unavailable field missing from diagnostic: %q", err.Error())
	}

	nilCause := WrapError(nil, KindInternal, "", "Op")
	if nilCause.Unwrap() != nil {
		t.Fatal("expected nil unwrap for nil cause")
	}
	if !errors.Is(nilCause, KindInternal) {
		t.Fatal("expected kind match without cause")
	}
	if errors.Is(nilCause, ErrUnsupported) {
		t.Fatal("unexpected sentinel match without cause")
	}
}

func TestErrorIsMatchesKindPointerAndStructuredError(t *testing.T) {
	err := WrapError(ErrInvalidCursor, KindNativeRejection, "demo", "ReadHistory")
	kind := KindNativeRejection
	if !errors.Is(err, &kind) {
		t.Fatal("expected pointer-to-kind match")
	}
	if !errors.Is(err, &Error{Kind: KindNativeRejection, Driver: "demo", Operation: "ReadHistory"}) {
		t.Fatal("expected structured error match")
	}
	if errors.Is(err, &Error{Kind: KindNativeRejection, Driver: "other", Operation: "ReadHistory"}) {
		t.Fatal("unexpected match for different driver")
	}
	if errors.Is(err, KindTimeout) {
		t.Fatal("unexpected timeout match")
	}
}

func TestErrorNilReceiverSafety(t *testing.T) {
	var err *Error
	if err.Error() == "" {
		t.Fatal("expected non-empty nil error string")
	}
	if err.Unwrap() != nil {
		t.Fatal("expected nil unwrap")
	}
	if err.Is(ErrUnsupported) {
		t.Fatal("expected false from nil receiver")
	}
	if err.WithWritten(true) != nil || err.WithUnavailable("x") != nil {
		t.Fatal("expected nil helpers to stay nil")
	}
	if err.GoString() == "" {
		t.Fatal("expected non-empty GoString")
	}
}

func TestAuthenticationRequiredKind(t *testing.T) {
	sentinel := ErrAuthenticationRequired
	err := WrapError(sentinel, KindAuthRequired, "demo", "Start")
	if !errors.Is(err, KindAuthRequired) {
		t.Fatal("expected KindAuthRequired match")
	}
	if !errors.Is(err, ErrAuthenticationRequired) {
		t.Fatal("expected ErrAuthenticationRequired in cause chain")
	}
	if errors.Is(err, KindNativeRejection) {
		t.Fatal("unexpected KindNativeRejection match")
	}
}

package engine

import (
	"errors"
	"fmt"
)

// ErrorCode is a stable category that host adapters can map to their own
// transport-specific error representation.
type ErrorCode string

const (
	CodeInvalidArgument    ErrorCode = "invalid_argument"
	CodeNotFound           ErrorCode = "not_found"
	CodeAlreadyExists      ErrorCode = "already_exists"
	CodeConflict           ErrorCode = "conflict"
	CodeFailedPrecondition ErrorCode = "failed_precondition"
	CodePermissionDenied   ErrorCode = "permission_denied"
	CodeUnavailable        ErrorCode = "unavailable"
	CodeDeadlineExceeded   ErrorCode = "deadline_exceeded"
	CodeCancelled          ErrorCode = "cancelled"
	CodeCursorExpired      ErrorCode = "cursor_expired"
	CodeInternal           ErrorCode = "internal"
)

// ServiceError is the stable error contract returned by EngineService methods.
// Cause is local diagnostic context and must never be forwarded by a transport
// adapter; only Code, Message, and Retryable cross the host boundary.
type ServiceError struct {
	Code      ErrorCode
	Message   string
	Retryable bool
	Cause     error `json:"-"`
}

func (e *ServiceError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return string(e.Code)
}

// Unwrap preserves local error inspection without making the cause part of the
// transport-facing error contract.
func (e *ServiceError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// NewServiceError constructs an engine error with an optional local cause.
func NewServiceError(code ErrorCode, message string, retryable bool, cause error) *ServiceError {
	return &ServiceError{Code: code, Message: message, Retryable: retryable, Cause: cause}
}

// ErrorCodeOf extracts a stable service error code through wrapping.
func ErrorCodeOf(err error) (ErrorCode, bool) {
	var serviceErr *ServiceError
	if !errors.As(err, &serviceErr) || serviceErr == nil {
		return "", false
	}
	return serviceErr.Code, true
}

// IsCode reports whether err carries the requested service error code.
func IsCode(err error, code ErrorCode) bool {
	got, ok := ErrorCodeOf(err)
	return ok && got == code
}

// WrapServiceError adds local context while preserving the stable service error
// code and retryability classification.
func WrapServiceError(err error, message string) error {
	if err == nil {
		return nil
	}
	var serviceErr *ServiceError
	if !errors.As(err, &serviceErr) || serviceErr == nil {
		return fmt.Errorf("%s: %w", message, err)
	}
	return &ServiceError{
		Code:      serviceErr.Code,
		Message:   message,
		Retryable: serviceErr.Retryable,
		Cause:     err,
	}
}

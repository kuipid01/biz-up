package errors

import (
	stderrors "errors"
	"net/http"
)

type Kind uint8

const (
	KindInvalid Kind = iota + 1
	KindConflict
	KindUnauthenticated
	KindForbidden
	KindNotFound
	KindUnavailable
)

type Error struct {
	Kind          Kind
	Cause         error
	PublicMessage string
	PublicCode    string
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "application error"
}

func (e *Error) Unwrap() error {
	return e.Cause
}

func New(kind Kind, cause error) error {
	return &Error{Kind: kind, Cause: cause}
}

func Invalid(cause error) error {
	return New(KindInvalid, cause)
}
func Internal(cause error) error {
	return New(KindInvalid, cause)
}
func Unauthorized(cause error) error {
	return New(KindUnauthenticated, cause)
}

func Conflict(cause error) error {
	return New(KindConflict, cause)
}

func Unauthenticated(cause error) error {
	return New(KindUnauthenticated, cause)
}

func UnauthenticatedWithPublicMessage(cause error, message string) error {
	return &Error{
		Kind:          KindUnauthenticated,
		Cause:         cause,
		PublicMessage: message,
	}
}

func Forbidden(cause error) error {
	return New(KindForbidden, cause)
}

func NotFound(cause error) error {
	return New(KindNotFound, cause)
}

func Unavailable(cause error) error {
	return New(KindUnavailable, cause)
}

// WithCode adds a stable machine-readable code and optional public message to
// an existing application error while preserving its kind and cause.
func WithCode(err error, code, message string) error {
	var appErr *Error
	if !stderrors.As(err, &appErr) {
		return &Error{Kind: KindInvalid, Cause: err, PublicCode: code, PublicMessage: message}
	}
	clone := *appErr
	clone.PublicCode = code
	if message != "" {
		clone.PublicMessage = message
	}
	return &clone
}

// KindOf returns the kind of an application error, or 0 for plain errors.
func KindOf(err error) Kind {
	var appErr *Error
	if !stderrors.As(err, &appErr) {
		return 0
	}
	return appErr.Kind
}

func ErrorCode(err error) string {
	var appErr *Error
	if !stderrors.As(err, &appErr) {
		return ""
	}
	return appErr.PublicCode
}

func HTTPStatus(err error) (int, bool) {
	var appErr *Error
	if !stderrors.As(err, &appErr) {
		return 0, false
	}

	switch appErr.Kind {
	case KindInvalid:
		return http.StatusBadRequest, true
	case KindConflict:
		return http.StatusConflict, true
	case KindUnauthenticated:
		return http.StatusUnauthorized, true
	case KindForbidden:
		return http.StatusForbidden, true
	case KindNotFound:
		return http.StatusNotFound, true
	case KindUnavailable:
		return http.StatusServiceUnavailable, true
	default:
		return 0, false
	}
}

func PublicMessage(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "Request is invalid"
	case http.StatusConflict:
		return "Resource already exists"
	case http.StatusUnauthorized:
		return "Authentication required"
	case http.StatusForbidden:
		return "Access denied"
	case http.StatusNotFound:
		return "Resource not found"
	case http.StatusServiceUnavailable:
		return "Service unavailable"
	default:
		return http.StatusText(status)
	}
}

func ErrorPublicMessage(err error) string {
	var appErr *Error
	if !stderrors.As(err, &appErr) {
		return ""
	}
	return appErr.PublicMessage
}

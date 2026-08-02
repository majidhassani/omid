package apperror

import (
	"errors"
	"fmt"
)

type Kind string

const (
	Invalid         Kind = "INVALID"
	Validation      Kind = "VALIDATION_ERROR"
	NotFound        Kind = "NOT_FOUND"
	Conflict        Kind = "CONFLICT"
	Unauthorized    Kind = "UNAUTHORIZED"
	Forbidden       Kind = "FORBIDDEN"
	Internal        Kind = "INTERNAL"
	Unavailable     Kind = "UNAVAILABLE"
	Unauthenticated Kind = "UNAUTHENTICATED"
	RateLimited     Kind = "RATE_LIMITED"
)

type Error struct {
	Kind    Kind
	Code    string
	Message string
	Field   string
	Details map[string]any
	Err     error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return e.Message
	}
	return fmt.Sprintf("%s: %v", e.Message, e.Err)
}

func (e *Error) Unwrap() error {
	return e.Err
}

func New(kind Kind, message string) error {
	return &Error{Kind: kind, Message: message}
}

func NewField(field, message string) error {
	return &Error{Kind: Validation, Code: string(Validation), Message: message, Field: field}
}

func NewDetailed(kind Kind, code, message string, details map[string]any) error {
	return &Error{Kind: kind, Code: code, Message: message, Details: details}
}

func Wrap(kind Kind, message string, err error) error {
	return &Error{Kind: kind, Message: message, Err: err}
}

func KindOf(err error) Kind {
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr.Kind
	}
	return Internal
}

func MessageOf(err error) string {
	var appErr *Error
	if errors.As(err, &appErr) && appErr.Message != "" {
		return appErr.Message
	}
	return "unexpected error"
}

func CodeOf(err error) string {
	var appErr *Error
	if errors.As(err, &appErr) && appErr.Code != "" {
		return appErr.Code
	}
	return string(KindOf(err))
}

func FieldOf(err error) string {
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr.Field
	}
	return ""
}

func DetailsOf(err error) map[string]any {
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr.Details
	}
	return nil
}

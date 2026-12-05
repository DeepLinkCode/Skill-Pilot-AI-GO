// Package apperr defines error kinds shared by domain packages and mapped to
// HTTP status codes by the web layer.
package apperr

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrNotFound means the resource does not exist or is not owned by the caller.
	ErrNotFound = errors.New("not found")
	// ErrConflict means the request conflicts with current state (e.g. a duplicate or stale transition).
	ErrConflict = errors.New("conflict")
)

// Validation collects field-level input problems.
type Validation map[string]string

// Add records a problem for field.
func (v Validation) Add(field, msg string) { v[field] = msg }

// Err returns v as an error, or nil when empty.
func (v Validation) Err() error {
	if len(v) == 0 {
		return nil
	}
	return &ValidationError{Fields: v}
}

// ValidationError is returned when input is invalid.
type ValidationError struct{ Fields Validation }

func (e *ValidationError) Error() string {
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s: %s", k, e.Fields[k])
	}
	return "invalid input: " + strings.Join(parts, "; ")
}

// Invalid is a shortcut for a single-field validation error.
func Invalid(field, msg string) error { return Validation{field: msg}.Err() }

// IsValidation reports whether err is a ValidationError.
func IsValidation(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

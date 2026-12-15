package plugin

import (
	"context"
	"errors"
)

// The two codes of the contract that stand for no error of the closed set.
const (
	codeCanceled = "Canceled"
	codeInternal = "Internal"
)

// errInternal is what the core's side sees for an error of code Internal.
var errInternal = errors.New("internal error in the plugin")

// ErrorCode returns the contract's code for an error: the code of the error of the
// closed set that err is, Canceled for context.Canceled, and Internal for anything else.
// It returns "" for a nil error.
func ErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrAccessDenied):
		return "AccessDenied"
	case errors.Is(err, ErrNotEnabled):
		return "NotEnabled"
	case errors.Is(err, ErrUnsupported):
		return "Unsupported"
	case errors.Is(err, ErrCredentialsExpired):
		return "CredentialsExpired"
	case errors.Is(err, ErrThrottled):
		return "Throttled"
	case errors.Is(err, ErrUnavailable):
		return "Unavailable"
	case errors.Is(err, ErrRecordTooLarge):
		return "RecordTooLarge"
	case errors.Is(err, context.Canceled):
		return codeCanceled
	default:
		return codeInternal
	}
}

// errorOfCode returns the error that a code stands for on the core's side. A code it
// does not know stands for the same error as Internal.
func errorOfCode(code string) error {
	switch code {
	case "AccessDenied":
		return ErrAccessDenied
	case "NotEnabled":
		return ErrNotEnabled
	case "Unsupported":
		return ErrUnsupported
	case "CredentialsExpired":
		return ErrCredentialsExpired
	case "Throttled":
		return ErrThrottled
	case "Unavailable":
		return ErrUnavailable
	case "RecordTooLarge":
		return ErrRecordTooLarge
	case codeCanceled:
		return context.Canceled
	default:
		return errInternal
	}
}

// acrossTransport returns the error the core's side sees for a provider's error: the
// error its code stands for, with the provider's text. The provider's own error values
// do not cross a transport, so errors.Is finds none of them in the result.
func acrossTransport(err error) error {
	if err == nil {
		return nil
	}
	return codedError{is: errorOfCode(ErrorCode(err)), text: err.Error()}
}

// codedError is an error of the contract that keeps the text of the error it stands for.
type codedError struct {
	is   error
	text string
}

func (e codedError) Error() string { return e.text }

func (e codedError) Unwrap() error { return e.is }

package model

import (
	"errors"
)

// Check judges a model, nil when the model satisfies it.
type Check func(c *Cluster) error

// NamedCheck is a check under the name a plan shows it by.
type NamedCheck struct {
	Name  string // "incusos.ready"
	Check Check
}

// ErrWontRecover marks a check's failure that waiting won't fix.
var ErrWontRecover = errors.New("waiting won't help")

// WontRecover marks err as a failure waiting won't fix, keeping its text.
func WontRecover(err error) error {
	if err == nil {
		return nil
	}

	return wontRecover{err}
}

// wontRecover is an error that waiting won't fix.
type wontRecover struct {
	err error
}

// Error is the text of the wrapped error.
func (w wontRecover) Error() string {
	return w.err.Error()
}

// Unwrap gives the wrapped error and ErrWontRecover, so errors.Is finds either.
func (w wontRecover) Unwrap() []error {
	return []error{w.err, ErrWontRecover}
}

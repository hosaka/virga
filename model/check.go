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

	Summary string // what it checks, in one line of the help, "" for its name alone
	Covers  string // when it passes and what it leaves out, for the help, "" for nothing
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

// Unjudged marks err as the failure of a gate that couldn't be judged for a reason that the plan's gate of the name waitsOn reports. nil when err is nil.
func Unjudged(err error, waitsOn string) error {
	if err == nil {
		return nil
	}

	return notJudged{err: err, waitsOn: waitsOn}
}

// WaitsOn is the gate that err, marked by Unjudged, waits on, false for any other error. One that wraps or joins a marked one is another, since it can have a reason of its own.
func WaitsOn(err error) (gate string, unjudged bool) {
	n, unjudged := err.(notJudged)

	return n.waitsOn, unjudged
}

// notJudged is the failure of a gate that waits on another.
type notJudged struct {
	err     error
	waitsOn string
}

// Error is the text of the wrapped error.
func (n notJudged) Error() string {
	return n.err.Error()
}

// Unwrap gives the wrapped error, so errors.Is finds its marks.
func (n notJudged) Unwrap() error {
	return n.err
}

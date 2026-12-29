package model

import (
	"errors"
)

// Check judges a model. It returns nil when the model satisfies the check.
// Otherwise it returns an error that says what is wrong, in words that the
// person at the command line can act on.
//
// A check reads the model and nothing else. Virga calls it on every new
// observation while a gate or a wait is not satisfied yet, so the same model
// must give the same answer.
//
// If no later observation can satisfy the check, mark the error with
// [WontRecover], so that a wait ends at once.
type Check func(c *Cluster) error

// NamedCheck is a check with the name that Virga shows it by. A module returns
// its checks as NamedChecks, and the gates and the postconditions of a plan are
// NamedChecks too.
type NamedCheck struct {
	// Name is the name of the check. For a check of a module it is
	// "<module>.<check>", such as "incusos.ready", and the check's command
	// is then virga incusos ready. For a gate or a postcondition it is a
	// phrase, such as "the cluster is healthy".
	Name string

	// Check is the function that judges the model.
	Check Check

	// Summary says what the check looks at, in one line without a period at
	// the end. The help lists the check's command with it. If it is "", the
	// help says "Run the check <name>". Only a check of a module uses it.
	Summary string

	// Covers says when the check passes and what it leaves out, as one or
	// more paragraphs. The help of the check's command prints it. If it is
	// "", the help has no such paragraph. Only a check of a module uses it.
	Covers string
}

// ErrWontRecover is the mark of a failure that waiting won't fix. An error from
// [WontRecover] matches it with [errors.Is].
var ErrWontRecover = errors.New("waiting won't help")

// WontRecover marks err as a failure that waiting won't fix, and returns the
// marked error. The text of the error stays the same, and [errors.Is] finds
// both err and [ErrWontRecover] in the result. A nil err stays nil.
//
// A wait that gets such an error from its check fails at once and doesn't wait
// for its deadline. A gate that has time to hold refuses at once too.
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

// Unjudged marks err as the failure of a gate that couldn't judge the model,
// because of something that another gate of the same plan reports. waitsOn is
// the name of that other gate. The text of the error stays the same, and a nil
// err stays nil.
//
// While the other gate fails, Virga shows the marked gate as "not judged" with
// the name of the gate that it waits on, and not with a reason of its own. So
// the person reads the cause once.
func Unjudged(err error, waitsOn string) error {
	if err == nil {
		return nil
	}

	return notJudged{err: err, waitsOn: waitsOn}
}

// WaitsOn reports whether err is an error that [Unjudged] marked, and returns
// the name of the gate that it waits on. For any other error it returns "" and
// false.
//
// WaitsOn doesn't look into an error that wraps or joins a marked one. Such an
// error can have a reason of its own, so it counts as a failure of its gate.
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

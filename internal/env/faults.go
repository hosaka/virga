package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// keyLost holds the nodes a fault destroyed, a JSON array by name.
const keyLost = "user.virga.lost"

// Lost returns the names of the lost nodes. A node is lost after a test stopped
// its machine by force, as a power cut does, with the Kill method of
// [hosaka.cc/virga/harness.Cluster]. It stays lost until Virga starts it or
// installs it again, or until Virga goes back to a layer. virga env start
// doesn't start the machine of a lost node.
//
// Lost reads the list from the project on each call. It returns an empty list,
// and not nil, when no node is lost.
func (e *Env) Lost() ([]string, error) {
	keys, err := e.Project.Keys()
	if err != nil {
		return nil, err
	}

	nodes := []string{}

	value := keys[keyLost]
	if value == "" {
		return nodes, nil
	}

	err = json.Unmarshal([]byte(value), &nodes)
	if err != nil {
		return nil, fmt.Errorf("environment %s: %s: %w", e.Name, keyLost, err)
	}

	return nodes, nil
}

// SetLost replaces the list of the lost nodes with nodes. It stores the names
// sorted and each name once. An empty or nil list removes the stored list.
//
// SetLost only records. It stops and starts no machine.
func (e *Env) SetLost(nodes []string) error {
	return e.Project.SetKeys(map[string]string{keyLost: lostValue(nodes)})
}

// lostValue is nodes as user.virga.lost holds them, sorted and each once, "" for none, which Incus removes.
func lostValue(nodes []string) string {
	if len(nodes) == 0 {
		return ""
	}

	// A list of strings always marshals.
	value, _ := json.Marshal(slices.Compact(slices.Sorted(slices.Values(nodes))))

	return string(value)
}

// keyContinue is where a test that waits on a person learns it may go on.
const keyContinue = "user.virga.continue"

// What user.virga.continue holds while a test waits on a person, and once it may go on.
const (
	waiting   = "waiting"
	continued = "continued"
)

// ErrNotWaiting is the error that [Env.Continue] wraps when no test waits for a
// person in the environment.
var ErrNotWaiting = errors.New("no test waits on the environment")

// Pause records that a test waits for a person in the environment. Virga calls
// it when a test leaves an operation to a person: the test prints what to do,
// and it waits until the person runs virga env continue.
//
// After Pause, [Env.Continue] works and [Env.Continued] reports whether it ran.
// Call [Env.Unpause] when the wait is over.
func (e *Env) Pause() error {
	return e.Project.SetKeys(map[string]string{keyContinue: waiting})
}

// Continue tells the test that waits for a person that it can go on. The
// command virga env continue calls it.
//
// If no test waits, Continue changes nothing and returns an error that wraps
// [ErrNotWaiting]. That is the case before [Env.Pause], after [Env.Unpause],
// and after a first Continue.
func (e *Env) Continue() error {
	keys, err := e.Project.Keys()
	if err != nil {
		return err
	}

	value, err := continueFrom(keys[keyContinue])
	if err != nil {
		return &refusal{fmt.Sprintf("no test waits on environment %s. A test that leaves an operation to you prints its runbook, then says it waits for virga env continue", e.Name), err}
	}

	return e.Project.SetKeys(map[string]string{keyContinue: value})
}

// Continued reports whether [Env.Continue] ran since the last [Env.Pause]. It
// reads the project on each call.
func (e *Env) Continued() (bool, error) {
	keys, err := e.Project.Keys()
	if err != nil {
		return false, err
	}

	return keys[keyContinue] == continued, nil
}

// Unpause removes the record that a test waits for a person, whether
// [Env.Continue] ran or not.
func (e *Env) Unpause() error {
	return e.Project.SetKeys(map[string]string{keyContinue: ""})
}

// continueFrom is what virga env continue sets user.virga.continue to, from what it holds.
func continueFrom(value string) (string, error) {
	if value != waiting {
		return "", ErrNotWaiting
	}

	return continued, nil
}

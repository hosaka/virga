package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// keyLost holds the nodes a fault destroyed, a JSON array by name.
const keyLost = "user.virga.lost"

// Lost are the nodes a fault destroyed, user.virga.lost, by name.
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

// SetLost replaces the nodes a fault destroyed. None removes user.virga.lost.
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

// ErrNotWaiting means no test waits on a person in the environment.
var ErrNotWaiting = errors.New("no test waits on the environment")

// Pause marks that a test waits on a person, user.virga.continue set to waiting.
func (e *Env) Pause() error {
	return e.Project.SetKeys(map[string]string{keyContinue: waiting})
}

// Continue lets the test that waits on a person go on, user.virga.continue set to continued, and refuses with ErrNotWaiting unless one waits.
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

// Continued reports whether virga env continue was run since Pause.
func (e *Env) Continued() (bool, error) {
	keys, err := e.Project.Keys()
	if err != nil {
		return false, err
	}

	return keys[keyContinue] == continued, nil
}

// Unpause removes user.virga.continue.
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

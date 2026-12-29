package env

import (
	"encoding/json"
	"fmt"
	"time"
)

const keyUse = "user.virga.use"

// Use says who last used the cluster of an environment. Virga removes the
// record when it goes back to a layer, so the record is about the cluster as it
// is now. Virga reads it before a test replaces the cluster, so that a test
// doesn't delete work that a person did by hand.
type Use struct {
	// Command is the command that used the cluster, such as "virga cluster
	// join" or "go test TestJoin".
	Command string `json:"command"`

	// Test is true when a test started on the cluster, and false when a
	// person ran a command on it.
	Test bool `json:"test"`

	// Time is when the use started.
	Time time.Time `json:"time"`
}

// Use returns the last use of the cluster of the environment. It returns nil
// when the project stores none.
func (e *Env) Use() (*Use, error) {
	keys, err := e.Project.Keys()
	if err != nil {
		return nil, err
	}

	u, err := parseUse(keys[keyUse])
	if err != nil {
		return nil, fmt.Errorf("environment %s: %s: %w", e.Name, keyUse, err)
	}

	return u, nil
}

// SetUse stores u as the last use of the cluster of the environment. A nil u
// removes the stored use.
func (e *Env) SetUse(u *Use) error {
	value := ""

	if u != nil {
		doc, err := json.Marshal(u)
		if err != nil {
			return err
		}

		value = string(doc)
	}

	return e.Project.SetKeys(map[string]string{keyUse: value})
}

// parseUse reads the value of user.virga.use, nil for "".
func parseUse(value string) (*Use, error) {
	if value == "" {
		return nil, nil
	}

	u := &Use{}

	err := json.Unmarshal([]byte(value), u)
	if err != nil {
		return nil, err
	}

	return u, nil
}

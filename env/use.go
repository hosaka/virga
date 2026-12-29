package env

import (
	"encoding/json"
	"fmt"
	"time"
)

const keyUse = "user.virga.use"

// Use is who last used an environment's cluster since its layer was put there.
type Use struct {
	Command string    `json:"command"`
	Test    bool      `json:"test"` // a test started on it, not a person
	Time    time.Time `json:"time"`
}

// Use is the last use of the environment's cluster, nil when nothing is recorded since its layer was put there.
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

// SetUse records the last use of the environment's cluster, nil for none.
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

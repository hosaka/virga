package env

import (
	"encoding/json"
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

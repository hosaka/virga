package runtime

import (
	"os"
)

// Holder is the process that runs an operation, told from a later one with its PID by its boot and its start.
type Holder struct {
	Host  string `json:"host,omitempty"`
	PID   int    `json:"pid,omitempty"`
	Boot  string `json:"boot,omitempty"`  // the id of the host's boot
	Start uint64 `json:"start,omitempty"` // the process's start time, in the unit its OS gives
}

// holding reports whether rec is held by a process of another host, which this one can't tell is gone, or by the live process of this host that took it, not one that got its PID later.
func holding(rec Record) (elsewhere, here bool, err error) {
	if rec.Host == "" {
		return false, false, nil
	}

	host, err := os.Hostname()
	if err != nil {
		return false, false, err
	}

	if rec.Host != host {
		return true, false, nil
	}

	live, err := holderOf(rec.PID)

	return false, err == nil && live == rec.Holder, nil
}

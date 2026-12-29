package runtime

import (
	"os"
)

// Holder names the process that carries out an operation. A [Record] has one,
// so that Virga can tell whether the operation still runs. The zero Holder says
// that no process carries the operation out.
//
// The system can give the id of a process that ended to a later process. So a
// Holder also has the boot of the host and the start time of the process, and
// only a process with the same four values is the holder.
type Holder struct {
	// Host is the host name of the machine that the process runs on.
	Host string `json:"host,omitempty"`

	// PID is the id of the process.
	PID int `json:"pid,omitempty"`

	// Boot is the id that the kernel of the host gives its current boot. It
	// changes with each boot.
	Boot string `json:"boot,omitempty"`

	// Start is the start time of the process, in the unit of the operating
	// system. On Linux it is in clock ticks after the boot, and on macOS in
	// microseconds since 1970.
	Start uint64 `json:"start,omitempty"`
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

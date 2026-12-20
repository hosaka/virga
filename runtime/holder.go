package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Holder is the process that runs an operation, told from a later one with its PID by its boot and its start.
type Holder struct {
	Host  string `json:"host,omitempty"`
	PID   int    `json:"pid,omitempty"`
	Boot  string `json:"boot,omitempty"`  // the id of the host's boot, /proc/sys/kernel/random/boot_id
	Start uint64 `json:"start,omitempty"` // in clock ticks after the boot, field 22 of /proc/<pid>/stat
}

// holderOf is the holder that process pid of this host is, an error when /proc doesn't have it.
func holderOf(pid int) (Holder, error) {
	host, err := os.Hostname()
	if err != nil {
		return Holder{}, err
	}

	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return Holder{}, err
	}

	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return Holder{}, err
	}

	start, err := startTime(stat)
	if err != nil {
		return Holder{}, fmt.Errorf("/proc/%d/stat: %w", pid, err)
	}

	return Holder{Host: host, PID: pid, Boot: strings.TrimSpace(string(boot)), Start: start}, nil
}

// startTime is field 22 of a /proc/<pid>/stat, counted after field 2, the command in parentheses that may hold spaces.
func startTime(stat []byte) (uint64, error) {
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, errors.New("no command in parentheses")
	}

	fields := strings.Fields(string(stat[i+1:]))
	if len(fields) < 20 {
		return 0, fmt.Errorf("%d fields after the command, want 20 at least", len(fields))
	}

	return strconv.ParseUint(fields[19], 10, 64)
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

package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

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

// startTime is field 22 of a /proc/<pid>/stat, in clock ticks after the boot, counted after field 2, the command in parentheses that may hold spaces.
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

package runtime

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// holderOf is the holder that process pid of this host is, an error when the kernel doesn't have it.
func holderOf(pid int) (Holder, error) {
	host, err := os.Hostname()
	if err != nil {
		return Holder{}, err
	}

	boot, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return Holder{}, fmt.Errorf("kern.bootsessionuuid: %w", err)
	}

	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return Holder{}, fmt.Errorf("kern.proc.pid %d: %w", pid, err)
	}

	if int(info.Proc.P_pid) != pid {
		return Holder{}, fmt.Errorf("kern.proc.pid %d: no such process", pid)
	}

	started := info.Proc.P_starttime
	start := uint64(started.Sec)*1_000_000 + uint64(started.Usec) // microseconds since the epoch

	return Holder{Host: host, PID: pid, Boot: boot, Start: start}, nil
}

package fake

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// Runs reports whether process pid runs. One that ended is a zombie until its parent reaps it, which for an orphan is PID 1 and in a container may be never.
func Runs(pid int) bool {
	// Without a /proc, as on macOS, a zombie counts as running.
	stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))

	return syscall.Kill(pid, 0) == nil && !strings.Contains(string(stat), ") Z ")
}

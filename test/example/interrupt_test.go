package example

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// helperEnv is set for the helper that TestAnInterruptEndsWhatRuns starts.
const helperEnv = "VIRGA_TEST_EXAMPLE"

func TestAnInterruptEndsWhatRuns(t *testing.T) {
	if os.Getenv(helperEnv) != "" {
		sleep(t)

		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}

	helper := []string{exe, "-test.run=^TestAnInterruptEndsWhatRuns$"}

	tests := []struct {
		name   string
		args   []string
		signal syscall.Signal // to the process of args
	}{
		{"SIGTERM", helper, syscall.SIGTERM},
		{"SIGINT", helper, syscall.SIGINT},
		// The command behind the helper keeps the shell from running it in its own place.
		{"the shell that started it is killed", append([]string{"sh", "-c", `"$@"; :`, "sh"}, helper...), syscall.SIGKILL},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			output, stdout, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}

			defer output.Close()

			cmd := exec.Command(tt.args[0], tt.args[1:]...)
			cmd.Env = append(os.Environ(), helperEnv+"=1")
			cmd.Stdout = stdout

			err = cmd.Start()
			stdout.Close()

			if err != nil {
				t.Fatal(err)
			}

			started := []int{cmd.Process.Pid}

			t.Cleanup(func() {
				if t.Failed() {
					for _, pid := range started {
						_ = syscall.Kill(pid, syscall.SIGKILL)
					}
				}

				_ = cmd.Wait()
			})

			_ = output.SetReadDeadline(time.Now().Add(30 * time.Second))

			var pid, sleepPID int

			_, err = fmt.Fscanln(output, &pid, &sleepPID)
			if err != nil {
				t.Fatalf("reading the process ids of the helper and its sleep: %v", err)
			}

			started = append(started, pid, sleepPID)

			err = cmd.Process.Signal(tt.signal)
			if err != nil {
				t.Fatal(err)
			}

			// Each of the processes has the pipe open, so its end comes once all of them are gone.
			_ = output.SetReadDeadline(time.Now().Add(5 * time.Second))

			rest, err := io.ReadAll(output)
			if err != nil || !strings.HasPrefix(string(rest), "ended\n") {
				t.Fatalf("5s after the signal the helper printed %q and its output ends with %v, want it and its sleep gone", rest, err)
			}
		})
	}
}

// sleep runs sleep as the driver runs its commands, and prints both process ids and then that it ended.
func sleep(t *testing.T) {
	t.Helper()

	ctx, stop := interruptible(t.Context())
	defer stop()

	cmd := exec.CommandContext(ctx, "sleep", "60")
	cmd.Stdout = os.Stdout
	endable(cmd)

	err := cmd.Start()
	if err != nil {
		t.Fatal(err)
	}

	fmt.Println(os.Getpid(), cmd.Process.Pid)

	err = cmd.Wait()
	if ctx.Err() == nil {
		t.Fatalf("sleep ended with %v and without an interrupt", err)
	}

	fmt.Println("ended")
}

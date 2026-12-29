package env

import (
	"testing"
)

func TestDecide(t *testing.T) {
	tests := []struct {
		name, raw string
		dead      bool
		want      string
		wantPID   int
	}{
		{name: "this process", raw: `{"host":"here","pid":7}`, want: "ours"},
		{name: "a dead process here", raw: `{"host":"here","pid":8}`, dead: true, want: "taken", wantPID: 8},
		{name: "a live process here", raw: `{"host":"here","pid":8}`, want: "held", wantPID: 8},
		{name: "another host", raw: `{"host":"elsewhere","pid":8}`, dead: true, want: "held", wantPID: 8},
		{name: "no process id", raw: `{"host":"here","pid":-1}`, dead: true, want: "held"},
		{name: "not json", raw: "not json", dead: true, want: "held"},
		{name: "empty", raw: "", dead: true, want: "held"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked := false
			alive := func(pid int) bool {
				asked = true

				if pid != 8 {
					t.Fatalf("alive(%d), only 8 can be asked", pid)
				}

				return !tt.dead
			}

			ours, takenFrom, held := decide(tt.raw, "here", 7, alive)

			got, pid := "", 0

			switch {
			case ours && takenFrom == nil && held == nil:
				got = "ours"
			case !ours && takenFrom != nil && held == nil:
				got, pid = "taken", takenFrom.PID
			case !ours && takenFrom == nil && held != nil:
				got, pid = "held", held.PID
			default:
				t.Fatalf("decide(%q) = %v, %+v, %+v, want exactly one result", tt.raw, ours, takenFrom, held)
			}

			if got != tt.want || pid != tt.wantPID {
				t.Fatalf("decide(%q) is %s by pid %d, want %s by pid %d", tt.raw, got, pid, tt.want, tt.wantPID)
			}

			if asked && tt.raw != `{"host":"here","pid":8}` {
				t.Fatalf("decide(%q) asked whether a process is alive", tt.raw)
			}
		})
	}
}

package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"hosaka.cc/virga/internal/substrate"
)

const (
	lockProfile = "virga-lock"
	keyHolder   = "user.virga.holder"
)

// ErrLocked is the error that [Env.Lock] and [Delete] wrap when another process
// holds the lock of the environment. The text of the returned error names the
// holder.
var ErrLocked = errors.New("the environment is in use")

// ErrExists is the error that [Create] and [CheckFree] wrap when the server has
// an environment of the name already.
var ErrExists = errors.New("the environment already exists")

// ErrSchema is the error that [Open] wraps when another version of Virga stored
// the environment in a schema that this version can't read. The constant
// [Schema] is the schema that this version reads.
var ErrSchema = errors.New("this version of Virga can't read the environment")

// ErrNotFound is the error that [Open] and [ForceUnlock] wrap when the server
// has no environment of the name.
var ErrNotFound = errors.New("the environment doesn't exist")

// Holder is the process that holds the lock of an environment. The zero Holder
// stands for a lock whose holder Virga can't read.
type Holder struct {
	// Host is the host name of the computer that the process runs on.
	Host string `json:"host"`

	// PID is the process ID on that computer.
	PID int `json:"pid"`

	// Command is what the process said that it does when it took the lock,
	// such as "virga env start".
	Command string `json:"command"`

	// Started is when the process took the lock, to the second.
	Started time.Time `json:"started"`
}

// Lock takes the lock of the environment for this process. A Virga command
// locks the environment that it works on, and other commands are refused for
// that time. command says what this process does. Other processes see it as the
// Command of the [Holder].
//
// The result depends on who holds the lock:
//
//   - If the lock is free, Lock takes it and returns nil, nil.
//   - If this process holds it already, Lock changes nothing and returns nil,
//     nil.
//   - If a process of this host held it and is gone, Lock takes the lock over
//     and returns that holder as takenFrom.
//   - If any other process holds it, or a holder that Virga can't read, the
//     error wraps [ErrLocked] and its text names the holder.
//
// Lock never takes over the lock of a process on another host, because it can't
// tell whether that process still runs. Two processes that take over the same
// lock at the same moment can both get it.
//
// The lock is the profile virga-lock of the project. Lock doesn't set the
// Holder field of e.
func (e *Env) Lock(command string) (takenFrom *Holder, err error) {
	return lock(e.Project, e.Name, command)
}

// Unlock releases the lock of the environment when this process holds it. If
// another process holds the lock, or nobody, Unlock does nothing and returns
// nil.
func (e *Env) Unlock() error {
	host, err := os.Hostname()
	if err != nil {
		return err
	}

	holder, err := lockHolder(e.Project)
	if err != nil || holder == nil || holder.Host != host || holder.PID != os.Getpid() {
		return err
	}

	return e.Project.DeleteProfile(lockProfile)
}

// ForceUnlock releases the lock of the environment name on h, whoever holds it,
// and returns that holder. It returns nil, nil when the environment wasn't
// locked. The error wraps [ErrNotFound] when h has no environment of the name.
//
// ForceUnlock doesn't make sure that the holder is gone. If the holder still
// runs, two processes can change the environment at the same time.
func ForceUnlock(h *substrate.Host, name string) (*Holder, error) {
	p, err := openProject(h, name)
	if err != nil {
		return nil, err
	}

	holder, err := lockHolder(p)
	if err != nil || holder == nil {
		return nil, err
	}

	err = p.DeleteProfile(lockProfile)
	if err != nil {
		return nil, err
	}

	return holder, nil
}

func lock(p *substrate.Project, env, command string) (*Holder, error) {
	host, err := os.Hostname()
	if err != nil {
		return nil, err
	}

	me, err := json.Marshal(Holder{Host: host, PID: os.Getpid(), Command: command, Started: time.Now().Truncate(time.Second)})
	if err != nil {
		return nil, err
	}

	config := map[string]string{keyHolder: string(me)}

	created, err := p.CreateProfile(lockProfile, config)
	if err != nil || created {
		return nil, err
	}

	current, found, err := p.ProfileConfig(lockProfile)
	if err != nil {
		return nil, err
	}

	// Its holder released it since the create, so it's free again.
	if !found {
		return lock(p, env, command)
	}

	ours, dead, held := decide(current[keyHolder], host, os.Getpid(), alive)
	if ours {
		return nil, nil
	}

	if held != nil {
		return nil, inUse(env, held)
	}

	// The holder's process is gone. A takeover is best effort, two at once can each delete the other's lock.
	err = p.DeleteProfile(lockProfile)
	if err != nil {
		return nil, err
	}

	created, err = p.CreateProfile(lockProfile, config)
	if err != nil {
		return nil, err
	}

	// Another process took the dead holder's lock first.
	if !created {
		current, _, err = p.ProfileConfig(lockProfile)
		if err != nil {
			return nil, err
		}

		return nil, inUse(env, parseHolder(current[keyHolder]))
	}

	return dead, nil
}

// decide judges the holder of a lock that exists. Exactly one of its results is set.
func decide(raw, host string, pid int, alive func(pid int) bool) (ours bool, takenFrom, held *Holder) {
	h := parseHolder(raw)

	switch {
	case !h.known() || h.Host != host:
		return false, nil, h
	case h.PID == pid:
		return true, nil, nil
	case alive(h.PID):
		return false, nil, h
	default:
		return false, h, nil
	}
}

// parseHolder reads a lock's holder. A value that doesn't name a host and a process is the zero holder.
func parseHolder(raw string) *Holder {
	h := &Holder{}

	err := json.Unmarshal([]byte(raw), h)
	if err != nil || !h.known() {
		return &Holder{}
	}

	return h
}

func (h *Holder) known() bool {
	return h.Host != "" && h.PID > 0
}

// lockHolder is the holder of the project's lock, nil when it's free.
func lockHolder(p *substrate.Project) (*Holder, error) {
	config, found, err := p.ProfileConfig(lockProfile)
	if err != nil || !found {
		return nil, err
	}

	return parseHolder(config[keyHolder]), nil
}

// alive tells whether a process of this host exists.
func alive(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func inUse(env string, h *Holder) error {
	advice := fmt.Sprintf("When that process is gone, run: virga env unlock %s", env)

	if !h.known() {
		return &refusal{fmt.Sprintf("environment %s is in use by an unknown holder. %s", env, advice), ErrLocked}
	}

	return &refusal{fmt.Sprintf("environment %s is in use by %s (pid %d on %s, since %s). %s", env, h.Command, h.PID, h.Host, h.Started.Format(time.RFC3339), advice), ErrLocked}
}

// refusal is an error with its own text that errors.Is matches to its sentinel.
type refusal struct {
	text     string
	sentinel error
}

func (r *refusal) Error() string {
	return r.text
}

func (r *refusal) Unwrap() error {
	return r.sentinel
}

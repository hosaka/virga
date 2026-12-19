package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"hosaka.cc/virga/substrate"
)

const (
	lockProfile = "virga-lock"
	keyHolder   = "user.virga.holder"
)

// ErrLocked means another process holds the environment's lock.
var ErrLocked = errors.New("the environment is in use")

// ErrExists means an environment of that name is already on the host.
var ErrExists = errors.New("the environment already exists")

// ErrSchema means the environment's keys are of a schema this Virga can't read.
var ErrSchema = errors.New("the environment's schema isn't the one this Virga reads")

// ErrNotFound means the host has no environment of that name.
var ErrNotFound = errors.New("the environment doesn't exist")

// Holder is the process that holds an environment's lock. Its zero value is a holder that can't be told.
type Holder struct {
	Host    string    `json:"host"`
	PID     int       `json:"pid"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}

// Lock takes the environment's lock for this process. takenFrom is the dead holder whose lock was taken over.
func (e *Env) Lock(command string) (takenFrom *Holder, err error) {
	return lock(e.Project, e.Name, command)
}

// Unlock releases the lock when this process holds it, else does nothing.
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

// ForceUnlock releases an environment's lock whoever holds it, and returns that holder. It is nil when the environment wasn't locked.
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

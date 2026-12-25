// Package suite has what the system tests' processes share on one host.
package suite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const envsVariable = "VIRGA_SYSTEM_ENVS"

// placePoll is how long a claim waits between two tries.
var placePoll = time.Second

// envs is how many environments the tests use at once.
func envs() (int, error) {
	value := os.Getenv(envsVariable)
	if value == "" {
		return 1, nil
	}

	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s is %q, want a whole number from 1 up", envsVariable, value)
	}

	return n, nil
}

// place is one of the host's numbered places, held until the process exits. An unreferenced one is unlocked by its files' finalizers.
type place struct {
	number int
	locks  []*os.File
}

func (p *place) release() error {
	var errs []error
	for _, f := range slices.Backward(p.locks) {
		errs = append(errs, f.Close())
	}

	p.locks = nil

	return errors.Join(errs...)
}

// claim is what a process asks of the places in dir.
type claim struct {
	dir     string
	envs    int
	alone   bool
	holder  string
	giveUp  time.Time
	waiting func(string)
}

// take gives the lowest free place, or place 1 and the whole host to a claim that is alone.
func (c claim) take() (*place, error) {
	for tries := 0; ; tries++ {
		p, err := c.try()
		if err != nil || p != nil {
			return p, err
		}

		if !c.giveUp.IsZero() && time.Now().After(c.giveUp) {
			inUse, err := c.inUse()
			if err != nil {
				return nil, err
			}

			return nil, fmt.Errorf("no environment came free, %s. %s sets how many the tests use at once", inUse, envsVariable)
		}

		if tries == 0 && c.waiting != nil {
			inUse, err := c.inUse()
			if err != nil {
				return nil, err
			}

			c.waiting("waiting for an environment, " + inUse)
		}

		time.Sleep(placePoll)
	}
}

// try locks the host and then a place, and keeps neither unless it gets both.
func (c claim) try() (*place, error) {
	how, last := syscall.LOCK_SH, c.envs
	if c.alone {
		how, last = syscall.LOCK_EX, 1
	}

	host, err := lock(filepath.Join(c.dir, "host.lock"), how)
	if err != nil || host == nil {
		return nil, err
	}

	for number := 1; number <= last; number++ {
		p, err := c.idle(number)
		if err != nil {
			return nil, errors.Join(err, host.Close())
		}

		if p != nil {
			p.locks = append([]*os.File{host}, p.locks...)

			return p, nil
		}
	}

	return nil, host.Close()
}

// idle locks the place number when nobody holds it, and gives nil when somebody does.
func (c claim) idle(number int) (*place, error) {
	f, err := lock(c.placeFile(number), syscall.LOCK_EX)
	if err != nil || f == nil {
		return nil, err
	}

	err = f.Truncate(0)
	if err == nil {
		_, err = f.WriteAt([]byte(c.holder), 0)
	}

	if err != nil {
		return nil, errors.Join(err, f.Close())
	}

	return &place{number: number, locks: []*os.File{f}}, nil
}

func (c claim) placeFile(number int) string {
	return filepath.Join(c.dir, fmt.Sprintf("place-%d.lock", number))
}

// inUse says who holds the places that keep this claim waiting.
func (c claim) inUse() (string, error) {
	numbers, err := c.blocking()
	if err != nil {
		return "", err
	}

	of := c.envs

	var holders []string

	for _, number := range numbers {
		holder, held, err := c.holderOf(number)
		if err != nil {
			return "", err
		}

		if held {
			holders = append(holders, holder)
			of = max(of, number)
		}
	}

	return fmt.Sprintf("%d of %d in use: %s", len(holders), of, strings.Join(holders, ", ")), nil
}

// blocking are the numbers of the places that can keep this claim waiting, lowest first.
func (c claim) blocking() ([]int, error) {
	var numbers []int

	if !c.alone {
		for number := 1; number <= c.envs; number++ {
			numbers = append(numbers, number)
		}

		return numbers, nil
	}

	files, err := filepath.Glob(filepath.Join(c.dir, "place-*.lock"))
	if err != nil {
		return nil, err
	}

	for _, file := range files {
		var number int

		_, err = fmt.Sscanf(filepath.Base(file), "place-%d.lock", &number)
		if err != nil {
			return nil, fmt.Errorf("reading the number of the place %s: %w", file, err)
		}

		numbers = append(numbers, number)
	}

	slices.Sort(numbers)

	return numbers, nil
}

// holderOf is the holder's text of a place somebody holds. A free place still has its last holder's.
func (c claim) holderOf(number int) (string, bool, error) {
	free, err := lock(c.placeFile(number), syscall.LOCK_SH)
	if err != nil {
		return "", false, err
	}

	if free != nil {
		return "", false, free.Close()
	}

	text, err := os.ReadFile(c.placeFile(number))
	if err != nil {
		return "", false, err
	}

	if len(text) == 0 {
		return "an unnamed run", true, nil
	}

	return string(text), true, nil
}

// lock opens path and locks it without blocking. It gives nil when somebody else holds the lock.
func lock(path string, how int) (*os.File, error) {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return nil, err
	}

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}

	err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, f.Close()
	}

	if err != nil {
		return nil, errors.Join(err, f.Close())
	}

	return f, nil
}

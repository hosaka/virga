// Package suite has what the system tests share: their places on the host and the helpers of more than one area.
package suite

import (
	"errors"
	"fmt"
	"io/fs"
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

// place is a hold on one of the host's numbered places. Keep it referenced, or its files' finalizers unlock them.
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
		p, held, err := c.try()
		if err != nil || p != nil {
			return p, err
		}

		late := !c.giveUp.IsZero() && time.Now().After(c.giveUp)

		if late || tries == 0 && c.waiting != nil {
			waiting, gaveUp, err := c.texts(held)
			if err != nil {
				return nil, err
			}

			if late {
				return nil, gaveUp
			}

			c.waiting(waiting)
		}

		time.Sleep(placePoll)
	}
}

// try locks the host and then a place, and keeps neither unless it gets both. held is empty when it didn't get the host.
func (c claim) try() (p *place, held []int, err error) {
	how, last := syscall.LOCK_SH, c.envs
	if c.alone {
		how, last = syscall.LOCK_EX, 1
	}

	host, err := lock(filepath.Join(c.dir, "host.lock"), how)
	if err != nil || host == nil {
		return nil, nil, err
	}

	for number := 1; number <= last; number++ {
		p, err := c.idle(number)
		if err != nil {
			return nil, nil, errors.Join(err, host.Close())
		}

		if p != nil {
			p.locks = append([]*os.File{host}, p.locks...)

			return p, nil, nil
		}

		held = append(held, number)
	}

	return nil, held, host.Close()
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

// texts are what a claim says about a try that found held: while it waits, and when it gives up.
func (c claim) texts(held []int) (waiting string, gaveUp error, err error) {
	if c.alone {
		const used = "other system tests use it"

		return "waiting for the whole host, " + used, errors.New("the host didn't come free, " + used), nil
	}

	numbers, hint := held, ". "+envsVariable+" sets how many the tests use at once"
	inUse := fmt.Sprintf("%d of %d in use", len(held), c.envs)

	if len(held) == 0 {
		// Only a claim that is alone keeps the host from others, and it is in place 1.
		numbers, hint, inUse = []int{1}, "", "the whole host in use"
	}

	holders := make([]string, len(numbers))
	for i, number := range numbers {
		holders[i], err = c.holderOf(number)
		if err != nil {
			return "", nil, err
		}
	}

	inUse += ": " + strings.Join(holders, ", ")

	return "waiting for an environment, " + inUse, errors.New("no environment came free, " + inUse + hint), nil
}

// holderOf reads who wrote the place's file last, without locking it.
func (c claim) holderOf(number int) (string, error) {
	text, err := os.ReadFile(c.placeFile(number))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	if len(text) == 0 {
		return "an unnamed run", nil
	}

	return string(text), nil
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

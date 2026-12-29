package runtime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/model"
)

// Status says how the operation of a [Record] stands. It is [Unfinished],
// [Done] or [Abandoned].
type Status string

// The statuses of a record.
const (
	// Unfinished is the status of an operation from the moment that Virga
	// creates its record, before the first step, until the operation is
	// done or abandoned. A process carries the operation out now, or the
	// last run failed or was interrupted. A cluster has one unfinished
	// operation at most.
	Unfinished Status = "unfinished"

	// Done is the status of an operation that a run carried out to the end,
	// with every postcondition true.
	Done Status = "done"

	// Abandoned is the status of an unfinished operation that a person gave
	// up with virga operation abandon. Virga itself gives up the unfinished
	// operation of an environment before it restores a layer or creates the
	// environment again. Nobody can resume an abandoned operation.
	Abandoned Status = "abandoned"
)

// ErrNoRecord is the error that the methods of [Records] wrap when this machine
// has no record with the id. A text that doesn't have the form of an id gets
// the same error.
var ErrNoRecord = errors.New("no operation has that id")

// ErrRunning is the error of [Records.Wait] when the operation still runs at
// the end of the timeout.
var ErrRunning = errors.New("the operation is still running")

// waitInterval is how often Wait reads a record, which tests shorten.
var waitInterval = time.Second

// errNoName means a cluster's identity is empty, which only a server that gave no certificate fingerprint leaves it.
var errNoName = errors.New("the cluster has no name, its server gave no certificate fingerprint")

// Record is what Virga saves of one operation, so that virga operation resume
// can go on with it: which operation ran on which cluster, the arguments of
// each run, and how the operation stands. Virga saves two more things beside a
// record. [Records.Model] returns the model that the operation started from,
// and [Records.Log] returns the log.
//
// virga operation show prints a Record, as YAML or as JSON.
type Record struct {
	// ID is the id of the record, in the form of the id of a run, such as
	// "20261219-101530-1a2b3c4d". The first record that a run creates has
	// the id of that run.
	ID string `json:"id"`

	// Operation is the name of the operation after the name of its module,
	// such as "cluster.bootstrap".
	Operation string `json:"operation"`

	// Cluster is the identity of the cluster, as Identity of module.Target
	// returns it. It is "env:<name>:<id>" for an environment. For a real
	// cluster it is the fingerprint of the cluster's certificate, or
	// "remote:<name>" while the cluster forms.
	Cluster string `json:"cluster"`

	// Target is the name of the environment, or the name of the Incus
	// remote of the real cluster.
	Target string `json:"target"`

	// Virtual is true when the cluster is an environment.
	Virtual bool `json:"virtual"`

	// Args has the arguments of each run, in the order of Runs. Each
	// element is a JSON object with every argument of the operation under
	// its name. The last element has the arguments that count now.
	Args []json.RawMessage `json:"args"`

	// Runs has the id of each run that worked on the operation, the first
	// run first.
	Runs []string `json:"runs"`

	// Status says how the operation stands.
	Status Status `json:"status"`

	// Failure is the text of the error that the last run ended with. It is
	// "" when that run recorded no error, for example because it still
	// works or because the operation is done.
	Failure string `json:"failure,omitempty"`

	// Started is when Virga created the record, in UTC.
	Started time.Time `json:"started"`

	// Ended is when the operation was done or abandoned, in UTC. It is the
	// zero time while the operation is unfinished.
	Ended time.Time `json:"ended"`

	// Holder is the process that carries the operation out now. It is the
	// zero Holder when no process does. Its fields are fields of the
	// record's JSON.
	Holder
}

// Outcome is one line of the log of a record. It says how one entry of the plan
// ended in one run. An entry is one of these:
//
//   - A gate, which is a condition on the model that must hold before the first
//     step.
//   - A step, which is one change.
//   - A wait, which is a check that must hold within a deadline.
//   - A postcondition, which is a check that says that the operation worked.
//
// A step that Virga carried out has two lines: one when it started, and one
// when it ended. If the line of the end is missing, the step still runs or its
// process was killed.
type Outcome struct {
	// Time is when Virga wrote the line, in UTC.
	Time time.Time `json:"time"`

	// Run is the id of the run that wrote the line.
	Run string `json:"run"`

	// Section is the title of the section of the plan that the entry is in.
	// It is "" for an entry outside a section.
	Section string `json:"section,omitempty"`

	// Kind is "gate", "step", "wait" or "post", where "post" is a
	// postcondition.
	Kind string `json:"kind"`

	// Name is the name of the entry in the plan. The wait for all
	// postconditions together has the name "postconditions".
	Name string `json:"name"`

	// Outcome says how the entry ended. A gate and a postcondition have
	// "ok". A step has "started", and then "done", "failed" or "skipped",
	// where "skipped" says that the step was done already. A wait has
	// "done" or "failed".
	Outcome string `json:"outcome"`

	// Message is the error of an entry that failed. It is "" for every
	// other outcome.
	Message string `json:"message,omitempty"`

	// Unsent is true for a step that failed with an error that its Do
	// marked with plan.Unsent or plan.Refused. Such a request changed
	// nothing, so a resume takes the step for one that never started.
	Unsent bool `json:"unsent,omitempty"`

	// Answer is the error answer to the request of a failed step, as the
	// step kept it with plan.Refused. It is "" for every other line.
	Answer string `json:"answer,omitempty"`
}

// The files of a record's directory.
const (
	recordFile = "record.json"
	modelFile  = "model.json" // the model the plan was built from
	logFile    = "log.jsonl"  // an Outcome per line
)

// runID is the form of a run's id, and so of a record's.
var runID = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{8}$`)

// Records are the records of the operations that ran on this machine. Virga on
// another machine doesn't see them. [OpenRecords] returns them.
//
// The methods read the files anew on each call, so they see what another
// process wrote in the meantime. An id that no record has gives an error that
// wraps [ErrNoRecord].
type Records struct {
	dir string
}

// OpenRecords returns the records under stateDir, which is the directory of
// Virga's state. If stateDir is "", it uses [StateDir], as the commands of
// Virga do. A test gives "":
//
//	list, err := runtime.OpenRecords("").List()
//
// OpenRecords reads nothing and never fails. The records are in the directory
// operations under stateDir, which doesn't have to exist.
func OpenRecords(stateDir string) *Records {
	return &Records{dir: filepath.Join(cmp.Or(stateDir, StateDir()), "operations")}
}

// List returns every record, the newest first by its Started. It returns nil
// when there is none. It returns an error when one record can't be read.
func (s *Records) List() ([]Record, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var records []Record

	for _, entry := range entries {
		if !entry.IsDir() || !runID.MatchString(entry.Name()) {
			continue
		}

		rec, err := s.Get(entry.Name())

		// A kill cut its creation short.
		if errors.Is(err, ErrNoRecord) {
			continue
		}

		if err != nil {
			return nil, err
		}

		records = append(records, rec)
	}

	slices.SortFunc(records, func(a, b Record) int {
		return cmp.Or(b.Started.Compare(a.Started), strings.Compare(b.ID, a.ID))
	})

	return records, nil
}

// Get returns the record of the operation id. The error wraps [ErrNoRecord]
// when there is no such record.
func (s *Records) Get(id string) (Record, error) {
	data, err := s.read(id, recordFile)
	if err != nil {
		return Record{}, err
	}

	var rec Record

	err = json.Unmarshal(data, &rec)
	if err != nil {
		return Record{}, fmt.Errorf("the record of operation %s: %w", id, err)
	}

	return rec, nil
}

// Model returns the model that Virga saved when the operation id started, which
// is the model that the plan was made from. codec decodes the part of each
// module, so give the result of [module.Codec] for the modules that were loaded
// then:
//
//	m, err := runtime.OpenRecords("").Model(id, module.Codec(setup.Modules))
//
// Model returns the errors of [model.Decode], for example when the model has a
// part of a module that codec lacks.
func (s *Records) Model(id string, codec model.Codec) (*model.Cluster, error) {
	data, err := s.read(id, modelFile)
	if err != nil {
		return nil, err
	}

	return model.Decode(data, codec)
}

// Log returns the log of the operation id: one [Outcome] for each line, in the
// order in which Virga wrote them, over all runs. It leaves out a last line
// that is not whole, which a killed process can leave behind.
func (s *Records) Log(id string) ([]Outcome, error) {
	data, err := s.read(id, logFile)
	if err != nil {
		return nil, err
	}

	outcomes, _, err := parseLog(id, data)

	return outcomes, err
}

// parseLog is the outcomes in the log data of operation id and the length of their lines, without a last line a kill cut short.
func parseLog(id string, data []byte) ([]Outcome, int, error) {
	lines := slices.Collect(bytes.Lines(data))
	outcomes := make([]Outcome, 0, len(lines))
	length := 0

	for i, line := range lines {
		var out Outcome

		err := json.Unmarshal(line, &out)
		if i == len(lines)-1 && (err != nil || !bytes.HasSuffix(line, []byte("\n"))) {
			break
		}

		if err != nil {
			return nil, 0, fmt.Errorf("line %d of the log of operation %s: %w", i+1, id, err)
		}

		outcomes = append(outcomes, out)
		length += len(line)
	}

	return outcomes, length, nil
}

// mend cuts a last line a kill cut short off the log of operation id, so the next outcome appended is a line of its own.
func (s *Records) mend(id string) error {
	data, err := s.read(id, logFile)
	if err != nil {
		return err
	}

	_, length, err := parseLog(id, data)
	if err != nil || length == len(data) {
		return err
	}

	return os.Truncate(filepath.Join(s.dir, id, logFile), int64(length))
}

// Unfinished returns the record of the unfinished operation of cluster, or nil
// when the cluster has none. cluster is the identity of the cluster, as the
// Cluster of a [Record] has it. Unfinished returns an error for the identity
// "".
func (s *Records) Unfinished(cluster string) (*Record, error) {
	if cluster == "" {
		return nil, errNoName
	}

	records, err := s.List()
	if err != nil {
		return nil, err
	}

	for i := range records {
		if records[i].Status == Unfinished && records[i].Cluster == cluster {
			return &records[i], nil
		}
	}

	return nil, nil
}

// Wait waits until the operation id ended, and returns its record. The
// operation ended when it is done or abandoned, and when it is unfinished and
// no process carries it out any more. Wait reads the record at once and then
// every second.
//
// If the operation still runs after timeout, Wait returns the last record that
// it read and [ErrRunning]. If ctx ends first, it returns that record and the
// error of ctx. Virga can't tell whether a process on another host is gone, so
// an operation that such a process holds counts as running.
func (s *Records) Wait(ctx context.Context, id string, timeout time.Duration) (Record, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	tick := time.NewTicker(waitInterval)
	defer tick.Stop()

	for {
		rec, err := s.Get(id)
		if err != nil {
			return rec, err
		}

		ended, err := hasEnded(rec)
		if err != nil || ended {
			return rec, err
		}

		select {
		case <-ctx.Done():
			return rec, ctx.Err()
		case <-timer.C:
			return rec, ErrRunning
		case <-tick.C:
		}
	}
}

// hasEnded reports whether rec's operation has ended: it isn't unfinished, or no process of this host or another may still run it.
func hasEnded(rec Record) (bool, error) {
	if rec.Status != Unfinished {
		return true, nil
	}

	elsewhere, here, err := holding(rec)

	return !elsewhere && !here, err
}

// Abandon gives up the unfinished operation id: it sets the status of the
// record to [Abandoned]. It changes nothing on the cluster, and the record
// stays. If the operation is done or abandoned already, Abandon does nothing
// and returns nil.
//
// Abandon returns an error that wraps [ErrRefused] when a process on this host
// still carries the operation out, because that process writes the status again
// when it ends. It doesn't refuse an operation that a process on another host
// holds.
func (s *Records) Abandon(id string) error {
	rec, err := s.Get(id)
	if err != nil || rec.Status != Unfinished {
		return err
	}

	_, here, err := holding(rec)
	if err != nil {
		return err
	}

	if here {
		return refused(fmt.Sprintf("operation %s is still running, in process %d, which would overwrite the abandon as it ends. Stop that process first", id, rec.PID))
	}

	rec.Status, rec.Ended = Abandoned, time.Now().UTC()

	return s.save(rec)
}

// Delete removes the record of the operation id, with its model and its log. It
// returns an error that wraps [ErrRefused] when the operation is unfinished.
// Abandon the operation first.
func (s *Records) Delete(id string) error {
	rec, err := s.Get(id)
	if err != nil {
		return err
	}

	if rec.Status == Unfinished {
		return refused(fmt.Sprintf("operation %s is unfinished. Give it up first with virga operation abandon %s", id, id))
	}

	return os.RemoveAll(filepath.Join(s.dir, id))
}

// read is the contents of the file name in operation id's record, ErrNoRecord when there is none.
func (s *Records) read(id, name string) ([]byte, error) {
	if !runID.MatchString(id) {
		return nil, fmt.Errorf("%w: %s", ErrNoRecord, id)
	}

	data, err := os.ReadFile(filepath.Join(s.dir, id, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNoRecord, id)
	}

	return data, err
}

// create writes a new record with c, the model its plan was built from, and an empty log. record.json comes last, so a kill before leaves no record.
func (s *Records) create(rec Record, c *model.Cluster) error {
	if rec.Cluster == "" {
		return errNoName
	}

	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Join(s.dir, rec.ID)

	err = os.MkdirAll(s.dir, 0o700)
	if err != nil {
		return err
	}

	err = os.Mkdir(dir, 0o700)
	if err != nil {
		return err
	}

	err = os.WriteFile(filepath.Join(dir, modelFile), append(data, '\n'), 0o600)
	if err != nil {
		return err
	}

	err = os.WriteFile(filepath.Join(dir, logFile), nil, 0o600)
	if err != nil {
		return err
	}

	return s.save(rec)
}

// save replaces the record's record.json whole, through a temporary file renamed over it.
func (s *Records) save(rec Record) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}

	return replaceFile(filepath.Join(s.dir, rec.ID, recordFile), append(data, '\n'))
}

// appendOutcome adds out to the log of operation id as one whole line.
func (s *Records) appendOutcome(id string, out Outcome) error {
	data, err := json.Marshal(out)
	if err != nil {
		return err
	}

	f, err := os.OpenFile(filepath.Join(s.dir, id, logFile), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}

	_, err = f.Write(append(data, '\n'))
	if err != nil {
		f.Close()

		return err
	}

	return f.Close()
}

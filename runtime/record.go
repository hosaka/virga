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

// Status is where an operation's record stands.
type Status string

// The statuses of a record.
const (
	Unfinished Status = "unfinished"
	Done       Status = "done"
	Abandoned  Status = "abandoned"
)

// ErrNoRecord means no operation has that id.
var ErrNoRecord = errors.New("no operation has that id")

// ErrRunning means the operation hadn't ended when the wait's timeout passed.
var ErrRunning = errors.New("the operation is still running")

// waitInterval is how often Wait reads a record, which tests shorten.
var waitInterval = time.Second

// errNoName means a cluster's identity is empty, which only a server that gave no certificate fingerprint leaves it.
var errNoName = errors.New("the cluster has no name, its server gave no certificate fingerprint")

// Record is one operation: what ran, on which cluster, with which arguments, and how it stands.
type Record struct {
	ID        string            `json:"id"`        // as a run's id
	Operation string            `json:"operation"` // "cluster.bootstrap"
	Cluster   string            `json:"cluster"`   // Target.Identity
	Target    string            `json:"target"`    // the environment's name or the remote's
	Virtual   bool              `json:"virtual"`
	Args      []json.RawMessage `json:"args"` // one per run, the last is the current
	Runs      []string          `json:"runs"` // the id of each run
	Status    Status            `json:"status"`
	Failure   string            `json:"failure,omitempty"` // how the last run ended, "" when it's running or done
	Started   time.Time         `json:"started"`
	Ended     time.Time         `json:"ended"` // zero while unfinished
	Holder                      // zero when no process runs it
}

// Outcome is one line of a record's log.
type Outcome struct {
	Time    time.Time `json:"time"`
	Run     string    `json:"run"`
	Section string    `json:"section,omitempty"` // the title of the plan's section it is in
	Kind    string    `json:"kind"`              // "gate", "step", "wait", "post"
	Name    string    `json:"name"`
	Outcome string    `json:"outcome"` // "ok", "skipped", "started", "done", "failed"
	Message string    `json:"message,omitempty"`
	Unsent  bool      `json:"unsent,omitempty"` // of a failed step whose Do marked its error with plan.Unsent or plan.Refused
	Answer  string    `json:"answer,omitempty"` // the error answer plan.Refused kept, "" when the request never left
}

// The files of a record's directory.
const (
	recordFile = "record.json"
	modelFile  = "model.json" // the model the plan was built from
	logFile    = "log.jsonl"  // an Outcome per line
)

// runID is the form of a run's id, and so of a record's.
var runID = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{8}$`)

// Records are the operation records of this machine, <state>/virga/operations.
type Records struct {
	dir string
}

// OpenRecords is the records under stateDir, "" is StateDir().
func OpenRecords(stateDir string) *Records {
	return &Records{dir: filepath.Join(cmp.Or(stateDir, StateDir()), "operations")}
}

// List is every record, newest first.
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

// Get is the record of operation id.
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

// Model is the model the plan of operation id was built from, each part decoded by codec.
func (s *Records) Model(id string, codec model.Codec) (*model.Cluster, error) {
	data, err := s.read(id, modelFile)
	if err != nil {
		return nil, err
	}

	return model.Decode(data, codec)
}

// Log is the outcomes of operation id in the order they were logged, without a last line a kill cut short.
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

// Unfinished is the unfinished operation of cluster, nil when it has none.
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

// Wait is the record of operation id once it has ended: done, abandoned, or unfinished with no process that may run it.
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

// Abandon gives up the unfinished operation id, and refuses one the live process of this host that took it runs, which would overwrite the status as it ends. A record that ended already stays as it is.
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

// Delete removes the record of operation id, and refuses an unfinished one.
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

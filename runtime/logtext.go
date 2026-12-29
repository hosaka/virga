package runtime

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fatih/color"
)

// WriteLog writes the log of the operation id to w as text for a person. This
// is what virga operation log prints. If colored is true, the text has colors
// for a terminal.
//
// The text has a part for each run of the operation. A part starts with the id
// of the run. Then it has a line for each [Outcome], under the title of its
// section of the plan, in the form "<time> <kind> <name>: <outcome>,
// <message>". If the entry took 10 seconds or more, the line also says how
// long. The gates that held share one line. WriteLog leaves out the line that
// says that a step started when a later line says how the step ended. The part
// ends with the path of the log of the run, or with the path that the log had
// when the file is gone.
//
// WriteLog returns the errors of [Records.Log], and the error of w.
func (s *Records) WriteLog(w io.Writer, id string, colored bool) error {
	log, err := s.Log(id)
	if err != nil {
		return err
	}

	var runs []string

	for len(log) > 0 {
		end := slices.IndexFunc(log, func(out Outcome) bool { return out.Run != log[0].Run })
		if end < 0 {
			end = len(log)
		}

		runs = append(runs, style{colored: colored}.run(log[:end], s.fullLog(log[0].Run)))
		log = log[end:]
	}

	_, err = io.WriteString(w, strings.Join(runs, "\n"))

	return err
}

// fullLog says where the full log of run is, or was.
func (s *Records) fullLog(run string) string {
	path := filepath.Join(RunDir(filepath.Dir(s.dir), run), "log")

	_, err := os.Stat(path)
	if err != nil {
		return "full log: gone, it was " + path
	}

	return "full log: " + path
}

// run is the text of one run's outcomes, which are one at least, and its last line.
func (s style) run(log []Outcome, last string) string {
	var text strings.Builder

	text.WriteString(s.title("run "+log[0].Run) + "\n")

	gates := 0
	for gates < len(log) && log[gates].Kind == "gate" {
		gates++
	}

	if gates > 0 {
		text.WriteString(s.at(log[gates-1].Time) + counted(gates, "gate") + " " + s.status(gateOK) + "\n")
	}

	section := ""

	for i := gates; i < len(log); i++ {
		out := log[i]
		if out.Outcome == "started" && endsIn(out, log[i+1:]) {
			continue
		}

		if out.Section != section {
			section = out.Section
			text.WriteString("\n" + s.title(section) + "\n")
		}

		line := s.at(out.Time) + s.line(Event{Kind: out.Kind, Name: out.Name, Status: out.Outcome, Message: oneLine(out.Message), took: lasted(log[:i], out)})
		if section != "" {
			line = margin + line
		}

		text.WriteString(line + "\n")
	}

	text.WriteString("\n" + last + "\n")

	return text.String()
}

// at is the time at the start of a line.
func (s style) at(t time.Time) string {
	return s.paint(t.Format(time.RFC3339), color.Faint) + " "
}

// endsIn reports whether the step that start is of has its end in after.
func endsIn(start Outcome, after []Outcome) bool {
	return slices.ContainsFunc(after, func(out Outcome) bool { return out.Kind == start.Kind && out.Name == start.Name })
}

// lasted is how long the entry out took: a step since it started, and a wait since what came before it ended.
func lasted(before []Outcome, out Outcome) time.Duration {
	if len(before) == 0 {
		return 0
	}

	last := before[len(before)-1]
	if out.Kind == "wait" || last.Outcome == "started" && last.Name == out.Name {
		return out.Time.Sub(last.Time)
	}

	return 0
}

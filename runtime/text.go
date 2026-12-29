package runtime

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fatih/color"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// slow is how long a step runs until its line says so, and from which on an entry's end says how long it took. Tests shorten it.
var slow = 10 * time.Second

// verySlow is the duration from which on it is highlighted.
const verySlow = time.Minute

// noteWidth is the column a note's items wrap at.
const noteWidth = 100

const (
	margin         = "  "
	postconditions = "postconditions" // the title of their section and the name of their wait
)

// style is how the text for a person looks, plain unless colored.
type style struct {
	colored bool
}

// How the kinds of an event look. One that isn't here is plain.
var kindColors = map[string]color.Attribute{
	"step":    color.FgCyan,
	"wait":    color.FgMagenta,
	"gate":    color.FgBlue,
	"post":    color.FgBlue,
	"note":    color.FgHiBlue,
	"caution": color.FgYellow,
}

// How the statuses of an event look. One that isn't here is plain.
var statusColors = map[string]color.Attribute{
	"ok":       color.FgGreen,
	"done":     color.FgGreen,
	"started":  color.FgGreen,
	"restored": color.FgGreen,
	"built":    color.FgGreen,

	"to do":           color.Faint,
	"to check":        color.Faint,
	"done already":    color.Faint,
	"skipped":         color.Faint,
	"already stopped": color.Faint,

	"waiting":     color.FgYellow,
	"running":     color.FgYellow,
	"not judged":  color.FgYellow,
	"stale":       color.FgYellow,
	"no poweroff": color.FgYellow,
	"left down":   color.FgYellow,

	"failed":  color.FgRed,
	"refused": color.FgRed,
}

// paint is text with attrs, as it is when s has no color or there is nothing to paint.
func (s style) paint(text string, attrs ...color.Attribute) string {
	if !s.colored || text == "" || len(attrs) == 0 {
		return text
	}

	c := color.New(attrs...)
	c.EnableColor()

	return c.Sprint(text)
}

// from is text as colors has it for key.
func (s style) from(colors map[string]color.Attribute, key, text string) string {
	attr, ok := colors[key]
	if !ok {
		return text
	}

	return s.paint(text, attr)
}

func (s style) kind(kind string) string {
	return s.from(kindColors, kind, kind)
}

func (s style) status(status string) string {
	return s.from(statusColors, status, status)
}

// line is e in one line, <kind> <name>: <status>, <message>, <duration> without the parts that are empty.
func (s style) line(e Event) string {
	head := strings.Join(nonEmpty(s.kind(e.Kind), e.Name), " ")

	body := strings.Join(nonEmpty(s.status(e.Status), e.Message, s.took(e.took)), ", ")
	if body == "" {
		return head
	}

	return head + ": " + body
}

// took is the duration d of an entry, "" for one that wasn't slow.
func (s style) took(d time.Duration) string {
	switch {
	case d < slow:
		return ""
	case d < verySlow:
		return rounded(d)
	default:
		return s.paint(rounded(d), color.FgYellow)
	}
}

// rounded is d to the second, or to the millisecond below one.
func rounded(d time.Duration) string {
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}

	return d.Round(time.Second).String()
}

// gates is the line that those of gates that fold share, "27 gates ok", "" for none.
func (s style) gates(gates []model.NamedCheck, folds func(name string) bool) string {
	folded := 0

	for _, g := range gates {
		if folds(g.Name) {
			folded++
		}
	}

	switch folded {
	case 0:
		return ""
	case len(gates):
		return counted(folded, "gate") + " " + s.status(gateOK)
	default:
		return fmt.Sprintf("%d of %s %s", folded, counted(len(gates), "gate"), s.status(gateOK))
	}
}

// counted is n things, "no thing" for none.
func counted(n int, thing string) string {
	switch n {
	case 0:
		return "no " + thing
	case 1:
		return "1 " + thing
	default:
		return fmt.Sprintf("%d %ss", n, thing)
	}
}

// heading is the line above the section at of the plan's total, "[2/7] node-2".
func (s style) heading(title string, at, total int) string {
	return s.paint(fmt.Sprintf("[%d/%d]", at, total), color.Faint) + " " + s.title(title)
}

// title is a section's title as the help shows one.
func (s style) title(title string) string {
	return s.paint(title, color.FgHiCyan, color.Bold)
}

// note is n with its items under it, wrapped.
func (s style) note(n plan.Note) string {
	head := s.kind("note") + " " + n.Text
	if len(n.Items) == 0 {
		return head
	}

	return head + ":\n" + wrapped(n.Items, margin+margin, noteWidth-len(margin))
}

// summary is l as a line under the plan's header.
func (s style) summary(l plan.Summary) string {
	if !l.Caution {
		return margin + l.Text
	}

	return margin + s.paint("caution: "+l.Text, color.FgYellow, color.Bold)
}

// wrapped is items with commas between them, in lines after prefix that end within width unless one item is longer.
func wrapped(items []string, prefix string, width int) string {
	var (
		text strings.Builder
		at   int
	)

	for i, item := range items {
		if i < len(items)-1 {
			item += ","
		}

		switch {
		case i == 0:
			text.WriteString(prefix)
			at = len(prefix)
		case at+1+len(item) > width:
			text.WriteString("\n" + prefix)
			at = len(prefix)
		default:
			text.WriteString(" ")
			at++
		}

		text.WriteString(item)
		at += len(item)
	}

	return text.String()
}

// indented is text with each of its lines after prefix.
func indented(text, prefix string) string {
	lines := slices.Collect(strings.Lines(text))

	return prefix + strings.Join(lines, prefix)
}

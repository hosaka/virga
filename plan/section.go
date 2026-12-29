package plan

import (
	"slices"
	"strings"
)

// Section is a part of a plan that a person reads as one, such as the reboot of
// one member. Virga prints the title above the entries and the notes of the
// section.
type Section struct {
	// Title is the heading of the section. It is "" for what the plan got
	// before its first call of Section.
	Title string

	// Entries are the steps and the waits of the section, in order.
	Entries []Entry

	// Notes are the notes of the section, in order.
	Notes []Note
}

// Note is a line that Virga prints with the plan, for something that the person
// must know and that is not a step.
type Note struct {
	// Text is the line.
	Text string

	// Items are the things that the note is about, such as the names of
	// instances. Virga prints them under the line.
	Items []string
}

// String returns the note in one line: "<text>: <item>, <item>", or the text
// alone when the note has no items.
func (n Note) String() string {
	if len(n.Items) == 0 {
		return n.Text
	}

	return n.Text + ": " + strings.Join(n.Items, ", ")
}

// Summary is a line on what the operation is about to do. Virga prints the
// summary at the top of the plan, and again right before the person confirms.
type Summary struct {
	// Text is the line.
	Text string

	// Caution marks a line that the person must not miss, such as data that
	// the operation deletes or instances that it stops.
	Caution bool
}

// Section starts a new section with the heading title. The steps, the waits and
// the notes that are added from here on belong to it.
func (p *Plan) Section(title string) {
	p.sections = append(p.sections, Section{Title: title})
}

// Note adds a note to the last section of the plan, with the items that the
// note is about.
func (p *Plan) Note(text string, items ...string) {
	s := p.last()
	s.Notes = append(s.Notes, Note{Text: text, Items: items})
}

// Summary adds a line on what the operation does, for the summary of the plan.
func (p *Plan) Summary(text string) {
	p.summaries = append(p.summaries, Summary{Text: text})
}

// Caution adds a line to the summary of the plan that the person must not miss,
// such as data that the operation deletes.
func (p *Plan) Caution(text string) {
	p.summaries = append(p.summaries, Summary{Text: text, Caution: true})
}

// Sections returns the sections of the plan in order, without those that got no
// entry and no note.
func (p *Plan) Sections() []Section {
	return slices.DeleteFunc(slices.Clone(p.sections), func(s Section) bool { return len(s.Entries) == 0 && len(s.Notes) == 0 })
}

// Summaries returns the lines of the summary, in the order in which they were
// added.
func (p *Plan) Summaries() []Summary {
	return p.summaries
}

// Entries returns the steps and the waits of the plan, in the order in which
// they were added. A test of a plan function reads them to see what the plan
// does.
func (p *Plan) Entries() []Entry {
	var entries []Entry
	for _, s := range p.sections {
		entries = append(entries, s.Entries...)
	}

	return entries
}

// Notes returns the notes of the plan in the order in which they were added,
// each as one line.
func (p *Plan) Notes() []string {
	var notes []string

	for _, s := range p.sections {
		for _, n := range s.Notes {
			notes = append(notes, n.String())
		}
	}

	return notes
}

// add adds an entry to the plan's last section.
func (p *Plan) add(e Entry) {
	s := p.last()
	s.Entries = append(s.Entries, e)
}

// last is the section that entries and notes are added to.
func (p *Plan) last() *Section {
	if len(p.sections) == 0 {
		p.sections = []Section{{}}
	}

	return &p.sections[len(p.sections)-1]
}

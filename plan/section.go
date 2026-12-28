package plan

import (
	"slices"
	"strings"
)

// Section is a part of a plan that a person reads as one, such as one member's reboot.
type Section struct {
	Title   string // "" for what was added before the first Section
	Entries []Entry
	Notes   []Note
}

// Note is a line printed with the plan, with the items it is about.
type Note struct {
	Text  string
	Items []string
}

// String is the note in one line, "<text>: <item>, <item>".
func (n Note) String() string {
	if len(n.Items) == 0 {
		return n.Text
	}

	return n.Text + ": " + strings.Join(n.Items, ", ")
}

// Summary is a line on what the operation is about to do, which a person reads right before saying yes.
type Summary struct {
	Text    string
	Caution bool // what a person mustn't miss, such as data that is deleted or a run that will stop
}

// Section starts a section, which the entries and the notes added from here on are in.
func (p *Plan) Section(title string) {
	p.sections = append(p.sections, Section{Title: title})
}

// Note adds a note to the plan's last section, and the items it is about.
func (p *Plan) Note(text string, items ...string) {
	s := p.last()
	s.Notes = append(s.Notes, Note{Text: text, Items: items})
}

// Summary adds a line on what the operation does.
func (p *Plan) Summary(text string) {
	p.summaries = append(p.summaries, Summary{Text: text})
}

// Caution adds a line on what the operation does that a person mustn't miss.
func (p *Plan) Caution(text string) {
	p.summaries = append(p.summaries, Summary{Text: text, Caution: true})
}

// Sections are the plan's sections in order, without those that got neither an entry nor a note.
func (p *Plan) Sections() []Section {
	return slices.DeleteFunc(slices.Clone(p.sections), func(s Section) bool { return len(s.Entries) == 0 && len(s.Notes) == 0 })
}

// Summaries are the lines on what the operation does, in the order they were added.
func (p *Plan) Summaries() []Summary {
	return p.summaries
}

// Entries are the plan's steps and waits, in the order they were added.
func (p *Plan) Entries() []Entry {
	var entries []Entry
	for _, s := range p.sections {
		entries = append(entries, s.Entries...)
	}

	return entries
}

// Notes are the plan's notes in the order they were added, each in one line.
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

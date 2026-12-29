package op

import (
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
)

// Arg describes one argument of an operation or of a local command, for the
// command line and its help. For an operation, [New] makes the Args from the
// arguments struct. For a [Local], the module writes them.
type Arg struct {
	// Name is the name of the argument. A positional argument shows as
	// <name> in the usage line, and a flag is --name.
	Name string

	// Help is the text that the help prints for the argument.
	Help string

	// Positional is true for a positional argument and false for a flag.
	Positional bool

	// List is true when the argument takes more than one value.
	List bool

	// Bool is true for a flag that takes no value.
	Bool bool
}

// reserved are the flags the CLI adds to every operation.
var reserved = []string{"dry-run", "yes", "detach", "cluster", "env", "format", "help"}

// text is a type that parses from a string and writes itself as one.
type text interface {
	encoding.TextMarshaler
	encoding.TextUnmarshaler
}

// kind is how an argument parses and how it's written.
type kind int

const (
	stringKind kind = iota
	boolKind
	intKind
	listKind
	textKind
)

// kindOf is the kind of an argument of type t, false for a type no argument can have.
func kindOf(t reflect.Type) (kind, bool) {
	switch {
	case reflect.PointerTo(t).Implements(reflect.TypeFor[text]()):
		return textKind, true
	case t == reflect.TypeFor[string]():
		return stringKind, true
	case t == reflect.TypeFor[bool]():
		return boolKind, true
	case t == reflect.TypeFor[int]():
		return intKind, true
	case t == reflect.TypeFor[[]string]():
		return listKind, true
	}

	return 0, false
}

// field is an argument and the index of the struct field that holds it.
type field struct {
	Arg
	index int
	kind  kind
}

// fields are the arguments of an arguments struct, in field order.
type fields []field

// fieldsOf are the arguments of the struct type t.
func fieldsOf(t reflect.Type) (fields, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("its arguments %s aren't a struct", t)
	}

	var fs fields

	named := map[string]string{} // the field of each argument so far, by the argument's name
	list := ""                   // the field of the positional list so far, which no positional may follow

	for i := range t.NumField() {
		sf := t.Field(i)
		if !sf.IsExported() && !tagged(sf) {
			continue
		}

		f, err := fieldOf(sf, i)
		if err != nil {
			return nil, err
		}

		switch {
		case named[f.Name] != "":
			return nil, fmt.Errorf("field %s is named %s, as field %s is", sf.Name, f.Name, named[f.Name])
		case f.Positional && list != "":
			return nil, fmt.Errorf("field %s is a positional list before the positional field %s", list, sf.Name)
		case f.Positional && f.List:
			list = sf.Name
		}

		named[f.Name] = sf.Name
		fs = append(fs, f)
	}

	return fs, nil
}

// tagged reports whether sf carries an arg or a flag tag.
func tagged(sf reflect.StructField) bool {
	_, positional := sf.Tag.Lookup("arg")
	_, flag := sf.Tag.Lookup("flag")

	return positional || flag
}

// fieldOf is the argument of sf, the field at index i.
func fieldOf(sf reflect.StructField, i int) (field, error) {
	argName, positional := sf.Tag.Lookup("arg")
	flagName, flag := sf.Tag.Lookup("flag")

	switch {
	case !positional && !flag:
		return field{}, fmt.Errorf("field %s has neither an arg nor a flag tag", sf.Name)
	case positional && flag:
		return field{}, fmt.Errorf("field %s has both an arg and a flag tag", sf.Name)
	case !sf.IsExported():
		return field{}, fmt.Errorf("field %s is unexported, so it can't be set", sf.Name)
	}

	name := flagName
	if positional {
		name = argName
	}

	k, ok := kindOf(sf.Type)

	switch {
	case !ok:
		return field{}, fmt.Errorf("field %s is a %s, not a string, bool, int, []string or text type", sf.Name, sf.Type)
	case name == "":
		return field{}, fmt.Errorf("field %s has an empty name", sf.Name)
	case positional && k == boolKind:
		return field{}, fmt.Errorf("field %s is a positional bool", sf.Name)
	case flag && slices.Contains(reserved, name):
		return field{}, fmt.Errorf("field %s is the flag %s, which every operation has", sf.Name, name)
	}

	arg := Arg{Name: name, Help: sf.Tag.Get("help"), Positional: positional, List: k == listKind, Bool: k == boolKind}

	return field{Arg: arg, index: i, kind: k}, nil
}

// named is the argument called name.
func (fs fields) named(name string) (field, bool) {
	i := slices.IndexFunc(fs, func(f field) bool { return f.Name == name })
	if i < 0 {
		return field{}, false
	}

	return fs[i], true
}

// parse sets v, a zero arguments struct, from base and then from each of values over it.
func (fs fields) parse(v reflect.Value, base json.RawMessage, values map[string][]string) error {
	if len(base) > 0 {
		var doc map[string]json.RawMessage

		err := json.Unmarshal(base, &doc)
		if err != nil {
			return fmt.Errorf("the arguments aren't a JSON object: %w", err)
		}

		for _, name := range slices.Sorted(maps.Keys(doc)) {
			f, ok := fs.named(name)
			if !ok {
				return fmt.Errorf("there is no argument %s", name)
			}

			err = f.decode(v.Field(f.index), doc[name])
			if err != nil {
				return err
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(values)) {
		f, ok := fs.named(name)
		if !ok {
			return fmt.Errorf("there is no argument %s", name)
		}

		err := f.set(v.Field(f.index), values[name])
		if err != nil {
			return err
		}
	}

	for _, f := range fs {
		if f.Positional && v.Field(f.index).IsZero() {
			return fmt.Errorf("argument %s is missing", f.Name)
		}
	}

	return nil
}

// decode sets v, the field's value, from its JSON.
func (f field) decode(v reflect.Value, raw json.RawMessage) error {
	var err error

	switch f.kind {
	case listKind:
		var list []string

		err = json.Unmarshal(raw, &list)
		setList(v, list)
	case textKind:
		err = decodeText(v, raw)
	default:
		err = json.Unmarshal(raw, v.Addr().Interface())
	}

	if err != nil {
		return fmt.Errorf("argument %s: %w", f.Name, err)
	}

	return nil
}

// set sets v, the field's value, from the values given for it.
func (f field) set(v reflect.Value, values []string) error {
	if f.kind == listKind {
		setList(v, values)

		return nil
	}

	if len(values) != 1 {
		return fmt.Errorf("argument %s takes one value, not %d", f.Name, len(values))
	}

	err := setValue(v, f.kind, values[0])
	if err != nil {
		return fmt.Errorf("argument %s: %w", f.Name, err)
	}

	return nil
}

// setValue sets v, a value of kind k that isn't a list, from s.
func setValue(v reflect.Value, k kind, s string) error {
	switch k {
	case boolKind:
		if s != "true" && s != "false" {
			return fmt.Errorf("%q isn't true or false", s)
		}

		v.SetBool(s == "true")
	case intKind:
		n, err := strconv.Atoi(s)
		if err != nil {
			return fmt.Errorf("%q isn't a whole number", s)
		}

		v.SetInt(int64(n))
	case textKind:
		return setText(v, s)
	default:
		v.SetString(s)
	}

	return nil
}

// setList sets v to a copy of list, nil when it's empty as a list's zero value is.
func setList(v reflect.Value, list []string) {
	if len(list) == 0 {
		v.SetZero()

		return
	}

	v.Set(reflect.ValueOf(slices.Clone(list)))
}

// decodeText sets v, a text type's value, from its JSON string.
func decodeText(v reflect.Value, raw json.RawMessage) error {
	var s string

	err := json.Unmarshal(raw, &s)
	if err != nil {
		return err
	}

	return setText(v, s)
}

// setText sets v, a text type's value, from s. An empty s is the zero value.
func setText(v reflect.Value, s string) error {
	v.SetZero()

	if s == "" {
		return nil
	}

	return textOf(v).UnmarshalText([]byte(s))
}

// json is v, an arguments struct, as an object keyed by the arguments' names in field order.
func (fs fields) json(v reflect.Value) json.RawMessage {
	b := []byte{'{'}

	for i, f := range fs {
		if i > 0 {
			b = append(b, ',')
		}

		b = append(b, marshal(f.Name)...)
		b = append(b, ':')
		b = append(b, f.json(v.Field(f.index))...)
	}

	return append(b, '}')
}

// json is the JSON of v, the field's value, an empty list as [] and a text type as its text.
func (f field) json(v reflect.Value) []byte {
	switch {
	case f.kind == listKind && v.Len() == 0:
		return []byte("[]")
	case f.kind == textKind:
		s, err := textOf(v).MarshalText()
		if err != nil {
			panic(fmt.Sprintf("op: argument %s has no text: %v", f.Name, err))
		}

		return marshal(string(s))
	}

	return marshal(v.Interface())
}

// marshal is the JSON of a string, a bool, an int or a list, which can't fail.
func marshal(value any) []byte {
	b, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("op: %v", err))
	}

	return b
}

// textOf is v, a text type's value, by its address so either method may have a pointer receiver.
func textOf(v reflect.Value) text {
	t, ok := v.Addr().Interface().(text)
	if !ok {
		panic(fmt.Sprintf("op: %s isn't a text type", v.Type()))
	}

	return t
}

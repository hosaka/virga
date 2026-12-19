package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
)

// Codec maps a module's name to the decoder of its part.
type Codec map[string]func(data []byte) (any, error)

// core is the Cluster without its MarshalJSON, so its fields encode as a plain struct.
type core Cluster

// MarshalJSON writes the model as one document: the core under "core", then each part under its module's name.
func (c *Cluster) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal((*core)(c))
	if err != nil {
		return nil, fmt.Errorf("the model's core: %w", err)
	}

	var buf bytes.Buffer

	buf.WriteString(`{"` + CoreName + `":`)
	buf.Write(data)

	for _, module := range c.Modules() {
		name, err := json.Marshal(module)
		if err != nil {
			return nil, err
		}

		part, err := json.Marshal(c.parts[module])
		if err != nil {
			return nil, fmt.Errorf("the model's part of module %s: %w", module, err)
		}

		buf.WriteByte(',')
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(part)
	}

	buf.WriteByte('}')

	return buf.Bytes(), nil
}

// Decode reads a model document, each part by its module's decoder in codec.
func Decode(data []byte, codec Codec) (*Cluster, error) {
	doc := map[string]json.RawMessage{}

	err := json.Unmarshal(data, &doc)
	if err != nil {
		return nil, fmt.Errorf("the recorded model: %w", err)
	}

	raw, ok := doc[CoreName]
	if !ok || bytes.Equal(raw, []byte("null")) {
		return nil, fmt.Errorf("the recorded model has no %s", CoreName)
	}

	c := New()

	err = UnmarshalStrict(raw, (*core)(c))
	if err != nil {
		return nil, fmt.Errorf("the recorded model's core: %w", err)
	}

	delete(doc, CoreName)

	for _, module := range slices.Sorted(maps.Keys(doc)) {
		decode, ok := codec[module]
		if !ok {
			return nil, fmt.Errorf("the recorded model has a part of module %s, which this binary doesn't have", module)
		}

		part, err := decode(doc[module])
		if err != nil {
			return nil, fmt.Errorf("the recorded model's part of module %s: %w", module, err)
		}

		c.SetPart(module, part)
	}

	return c, nil
}

// UnmarshalStrict is json.Unmarshal refusing a key v has no field for, so a recording of fields the binary doesn't know is an error.
func UnmarshalStrict(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()

	err := d.Decode(v)
	if err != nil {
		return err
	}

	_, err = d.Token()
	if !errors.Is(err, io.EOF) {
		return errors.New("the JSON value is followed by more")
	}

	return nil
}

// Load reads a recorded model from a file.
func Load(path string, codec Codec) (*Cluster, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	c, err := Decode(data, codec)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return c, nil
}

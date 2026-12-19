package model

import (
	"bytes"
	"encoding/json"
	"fmt"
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

	buf.WriteString(`{"` + coreName + `":`)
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

	raw, ok := doc[coreName]
	if !ok || bytes.Equal(raw, []byte("null")) {
		return nil, fmt.Errorf("the recorded model has no %s", coreName)
	}

	c := New()

	err = json.Unmarshal(raw, (*core)(c))
	if err != nil {
		return nil, fmt.Errorf("the recorded model's core: %w", err)
	}

	delete(doc, coreName)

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

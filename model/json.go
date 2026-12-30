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

// Codec has the decoder of each module's part, by the name of the module. A
// decoder is the DecodePart of the module. The decoder is nil for a module that
// has no part. [Decode] and [Load] read a saved model with it, and the function
// Codec of [hosaka.cc/virga/module] makes one from a list of modules.
type Codec map[string]func(data []byte) (any, error)

// core is the Cluster without its MarshalJSON, so its fields encode as a plain struct.
type core Cluster

// MarshalJSON writes the model as one JSON object. The core is under the key
// "core". The part of each module follows under the name of the module, in the
// order of the names. This is the form of a saved model, which [Decode] reads.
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

// Decode reads a saved model from data, which is JSON as [Cluster.MarshalJSON]
// writes it. It decodes the part of each module with the decoder that codec has
// for that module. If that decoder is nil, Decode passes over the part, and the
// model has no part of that module.
//
// Decode returns an error when data has a part of a module that codec lacks,
// when the core has a field that this version of Virga doesn't know, and when a
// decoder fails.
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
			return nil, fmt.Errorf("the saved state has a part of module %s, which isn't loaded here", module)
		}

		if decode == nil {
			continue
		}

		part, err := decode(doc[module])
		if err != nil {
			return nil, fmt.Errorf("the recorded model's part of module %s: %w", module, err)
		}

		c.SetPart(module, part)
	}

	return c, nil
}

// UnmarshalStrict decodes the JSON in data into v, as [json.Unmarshal] does.
// But it returns an error for a key that v has no field for, and for anything
// that follows the first JSON value.
//
// Use it in the DecodePart of a module. A model that another version of the
// module saved is then an error, and not a part with fields missing.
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

// Load reads the saved model in the file at path, as [Decode] does. A test
// loads a model that virga model record saved, and judges checks and plans on
// it without a cluster.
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

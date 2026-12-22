package descriptor

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
)

// JSON renders descriptors as one ordered JSON array.
//
// Field order is fixed, descriptors follow the caller's order and the encoder
// never iterates a Go map, so the same input produces the same bytes on every
// run and platform. The contracts values marshal themselves: a qualified ID is
// its canonical string and a major-only schema version is the number 1.
func JSON(descriptors []Descriptor) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := jsontext.NewEncoder(&buffer, jsontext.WithIndent("  "))
	if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
		return nil, fmt.Errorf("descriptor: render: %w", err)
	}
	for _, descriptor := range descriptors {
		if err := writeDescriptorObject(encoder, descriptor); err != nil {
			return nil, err
		}
	}
	if err := encoder.WriteToken(jsontext.EndArray); err != nil {
		return nil, fmt.Errorf("descriptor: render: %w", err)
	}
	return buffer.Bytes(), nil
}

// writeDescriptorObject writes one validated descriptor object. The field
// order is shared by the node array and the graph document.
func writeDescriptorObject(encoder *jsontext.Encoder, descriptor Descriptor) error {
	if err := descriptor.Validate(); err != nil {
		return err
	}
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return fmt.Errorf("descriptor: render: %w", err)
	}
	fields := []struct {
		value any
		name  string
	}{
		{descriptor.SchemaVersion, "schema_version"},
		{descriptor.ID, "id"},
		{descriptor.Kind, "kind"},
		{descriptor.Name, "name"},
		{descriptor.Source, "source"},
		{descriptor.Evidence, "evidence"},
	}
	for _, field := range fields {
		if err := writeField(encoder, field.name, field.value); err != nil {
			return fmt.Errorf("descriptor: render: %w", err)
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return fmt.Errorf("descriptor: render: %w", err)
	}
	return nil
}

// writeField writes one object member. The value is marshalled by the standard
// library, so contracts values keep their own wire form.
func writeField(encoder *jsontext.Encoder, name string, value any) error {
	if err := encoder.WriteToken(jsontext.String(name)); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return encoder.WriteValue(jsontext.Value(data))
}

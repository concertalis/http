package descriptor

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
)

// JSON renders a graph as one ordered object with schema_version, nodes and
// edges. Nodes follow the descriptor field order and edges follow the container
// descriptor order. Two renders of the same graph produce the same bytes.
func (g Graph) JSON() ([]byte, error) {
	if err := g.SchemaVersion.Validate(); err != nil {
		return nil, fmt.Errorf("descriptor: graph schema_version: %w", err)
	}
	if g.SchemaVersion.Major != SchemaVersion.Major {
		return nil, fmt.Errorf("descriptor: graph schema_version: %s is not %s", g.SchemaVersion, SchemaVersion)
	}
	var buffer bytes.Buffer
	encoder := jsontext.NewEncoder(&buffer, jsontext.WithIndent("  "))
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	if err := writeField(encoder, "schema_version", g.SchemaVersion); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	if err := encoder.WriteToken(jsontext.String("nodes")); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	for _, node := range g.Nodes {
		if err := writeDescriptorObject(encoder, node); err != nil {
			return nil, err
		}
	}
	if err := encoder.WriteToken(jsontext.EndArray); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	if err := encoder.WriteToken(jsontext.String("edges")); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	for _, edge := range g.Edges {
		if err := writeEdgeObject(encoder, edge); err != nil {
			return nil, err
		}
	}
	if err := encoder.WriteToken(jsontext.EndArray); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return nil, fmt.Errorf("descriptor: render graph: %w", err)
	}
	return buffer.Bytes(), nil
}

func writeEdgeObject(encoder *jsontext.Encoder, edge Edge) error {
	if err := edge.Validate(); err != nil {
		return err
	}
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return fmt.Errorf("descriptor: render graph: %w", err)
	}
	fields := []struct {
		value any
		name  string
	}{
		{edge.From, "from"},
		{edge.Kind, "kind"},
		{edge.To, "to"},
		{edge.Confidence, "confidence"},
		{edge.Evidence, "evidence"},
	}
	for _, field := range fields {
		if err := writeField(encoder, field.name, field.value); err != nil {
			return fmt.Errorf("descriptor: render graph: %w", err)
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return fmt.Errorf("descriptor: render graph: %w", err)
	}
	return nil
}

package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/concertalis/validator"
)

// Presence records how a request source supplied a field: absent, explicitly
// null, or present with a value, including the Go zero value.
type Presence uint8

const (
	// PresenceAbsent means the source did not contain the field.
	PresenceAbsent Presence = iota + 1
	// PresenceNull means the body contained an explicit null.
	PresenceNull
	// PresencePresent means the source contained a value.
	PresencePresent
)

// String renders the presence name.
func (p Presence) String() string {
	switch p {
	case PresenceAbsent:
		return "absent"
	case PresenceNull:
		return "null"
	case PresencePresent:
		return "present"
	default:
		return "unknown"
	}
}

// Bindings records the presence of every field the binder observed. A key is
// the source name: a path, query or header tag value, or the JSON name of a body
// field. It is the transport half of the validator contract, which needs to
// distinguish a missing field from an explicit zero.
type Bindings struct {
	fields map[string]Presence
}

// Presence reports how a source supplied a field. A field the binder did not
// observe is absent, never zero.
func (b Bindings) Presence(field string) Presence {
	if presence, ok := b.fields[field]; ok {
		return presence
	}
	return PresenceAbsent
}

// FieldOf converts a binding's presence and decoded value into the
// validator.Field validator constraints take: absent stays absent, null stays
// null, and a present value including the Go zero value is present.
func FieldOf[T any](b Bindings, name string, value T) validator.Field[T] {
	switch b.Presence(name) {
	case PresenceAbsent:
		return validator.Absent[T]()
	case PresenceNull:
		return validator.Null[T]()
	default:
		return validator.Present(value)
	}
}

// routeValidation is the type-erased validation step a route holds. It keeps
// validator types out of the Router and Route declarations.
type routeValidation func(value any, bindings Bindings) validator.Violations

// ValidateWith installs a validation step over the decoded input. It runs after
// binding and before the handler. Every violation becomes one field entry of a
// 422 problem, so a client receives all failing paths in one response.
//
// The function is the application's: it builds its constraints from
// github.com/concertalis/validator and uses bindings to supply the presence of
// each field. httpx never invents a zero for a field the request did not send.
func (r *Route) ValidateWith[In any](validate func(in In, bindings Bindings) validator.Violations) *Route {
	if validate == nil {
		r.validate = nil
		return r
	}
	r.validate = func(value any, bindings Bindings) validator.Violations {
		in, ok := value.(In)
		if !ok {
			return nil
		}
		return validate(in, bindings)
	}
	return r
}

// bindRequest decodes a typed input value from path, query, header and JSON body
// sources. Body decoding rejects unknown fields and exactly one JSON value; the
// default or configured MaxBodyBytes bounds everything read.
func bindRequest[In any](route *Route, w http.ResponseWriter, req *http.Request) (In, Bindings, error) {
	var in In
	bindings := Bindings{fields: make(map[string]Presence)}
	value := reflect.ValueOf(&in).Elem()
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			value.Set(reflect.New(value.Type().Elem()))
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return in, bindings, bindNonStruct(&in, route, w, req)
	}

	body, err := readRequestBody(route, w, req)
	if err != nil {
		return in, bindings, err
	}
	raw, err := decodeBodyObject(body)
	if err != nil {
		return in, bindings, err
	}

	fields := describeFields(value.Type())
	for _, field := range fields {
		if field.source == SourceMultipart {
			return in, bindings, NewProblem(http.StatusNotImplemented, "NOT_IMPLEMENTED", "Not Implemented").
				WithDetail("Multipart request binding is not part of this release.")
		}
	}
	if err := bindBody(value, fields, raw, &bindings); err != nil {
		return in, bindings, err
	}
	if err := bindPathQueryHeader(value, fields, req, &bindings); err != nil {
		return in, bindings, err
	}
	return in, bindings, nil
}

// bindNonStruct decodes a body into a non-struct input, which has no field tags
// to consult. Presence is not tracked for such a value.
func bindNonStruct[In any](in *In, route *Route, w http.ResponseWriter, req *http.Request) error {
	body, err := readRequestBody(route, w, req)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(in); err != nil {
		return decodeProblem(err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return decodeProblem(errTrailingData)
	}
	return nil
}

// readRequestBody applies the request body limit and reads the body once. A
// zero MaxBodyBytes uses DefaultMaxBodyBytes; a negative value disables the
// limit explicitly.
func readRequestBody(route *Route, w http.ResponseWriter, req *http.Request) ([]byte, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	limit := route.router.cfg.MaxBodyBytes
	if limit == 0 {
		limit = DefaultMaxBodyBytes
	}
	var reader io.Reader = req.Body
	if limit > 0 {
		reader = http.MaxBytesReader(w, req.Body, limit)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, decodeProblem(err)
	}
	return body, nil
}

// decodeBodyObject decodes one JSON object into raw members so the binder can
// tell an absent key from an explicit null.
func decodeBodyObject(body []byte) (map[string]json.RawMessage, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, decodeProblem(err)
	}
	return raw, nil
}

func bindBody(value reflect.Value, fields []fieldBinding, raw map[string]json.RawMessage, bindings *Bindings) error {
	if len(raw) == 0 {
		return nil
	}
	byName := make(map[string]int, len(fields))
	for index, field := range fields {
		if field.source == SourceBody {
			byName[field.name] = index
		}
	}

	unknown := make([]string, 0)
	for key, member := range raw {
		index, ok := byName[key]
		if !ok {
			index, ok = caseInsensitive(byName, key)
		}
		if !ok {
			unknown = append(unknown, key)
			continue
		}
		field := fields[index]
		target := value.FieldByIndex(field.index)
		if bytes.Equal(bytes.TrimSpace(member), []byte("null")) {
			bindings.fields[field.name] = PresenceNull
			continue
		}
		if err := json.Unmarshal(member, target.Addr().Interface()); err != nil {
			return fieldProblem(field.name, err)
		}
		bindings.fields[field.name] = PresencePresent
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		problem := invalidRequest().
			WithDetail("The request body contains fields this endpoint does not accept.")
		for _, name := range unknown {
			problem = problem.WithFieldProblems(FieldProblem{
				Field:   name,
				Code:    "UNKNOWN_FIELD",
				Message: "httpx.unknown_field",
				Detail:  "The field is not part of the request DTO.",
			})
		}
		return problem
	}
	return nil
}

func bindPathQueryHeader(value reflect.Value, fields []fieldBinding, req *http.Request, bindings *Bindings) error {
	query := req.URL.Query()
	for _, field := range fields {
		target := value.FieldByIndex(field.index)
		switch field.source {
		case SourcePath:
			raw := req.PathValue(field.name)
			if raw == "" {
				continue
			}
			bindings.fields[field.name] = PresencePresent
			if err := setScalar(target, []string{raw}); err != nil {
				return invalidValue(field.name, target)
			}
		case SourceQuery:
			values, ok := query[field.name]
			if !ok {
				continue
			}
			bindings.fields[field.name] = PresencePresent
			if err := setScalar(target, values); err != nil {
				return invalidValue(field.name, target)
			}
		case SourceHeader:
			values := req.Header.Values(field.name)
			if len(values) == 0 {
				continue
			}
			bindings.fields[field.name] = PresencePresent
			if err := setScalar(target, values); err != nil {
				return invalidValue(field.name, target)
			}
		}
	}
	return nil
}

// fieldBinding records one DTO field's source and the name it answers to.
type fieldBinding struct {
	name   string
	index  []int
	source Source
}

// describeFields reads the source tags of a flat DTO struct. A field with no
// source tag participates in the JSON body. A multipart field is recorded as a
// source but is not decoded by this wave.
func describeFields(t reflect.Type) []fieldBinding {
	uploadType := reflect.TypeFor[Upload]()
	fields := make([]fieldBinding, 0, t.NumField())
	for index := range t.NumField() {
		field := t.Field(index)
		if !field.IsExported() {
			continue
		}
		binding := fieldBinding{index: []int{index}, source: SourceBody}
		switch {
		case field.Type == uploadType || field.Type == reflect.SliceOf(uploadType):
			binding.source = SourceMultipart
			binding.name = field.Name
		case field.Tag.Get("path") != "":
			binding.source = SourcePath
			binding.name = field.Tag.Get("path")
		case field.Tag.Get("query") != "":
			binding.source = SourceQuery
			binding.name = field.Tag.Get("query")
		case field.Tag.Get("header") != "":
			binding.source = SourceHeader
			binding.name = field.Tag.Get("header")
		case field.Tag.Get("json") == "-":
			continue
		default:
			binding.name = jsonName(field)
		}
		fields = append(fields, binding)
	}
	return fields
}

// setScalar parses a source value into the field's Go type. A repeated query
// parameter or header line feeds a slice field; any other field takes the first
// value.
func setScalar(field reflect.Value, raw []string) error {
	if len(raw) == 0 {
		return nil
	}
	if field.Type() == reflect.TypeFor[time.Duration]() {
		value, err := time.ParseDuration(raw[0])
		if err != nil {
			return err
		}
		field.SetInt(int64(value))
		return nil
	}
	if field.Type() == reflect.TypeFor[time.Time]() {
		value, err := time.Parse(time.RFC3339, raw[0])
		if err != nil {
			return err
		}
		field.Set(reflect.ValueOf(value))
		return nil
	}

	switch field.Kind() {
	case reflect.String:
		field.SetString(raw[0])
	case reflect.Bool:
		value, err := strconv.ParseBool(raw[0])
		if err != nil {
			return err
		}
		field.SetBool(value)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		value, err := strconv.ParseInt(raw[0], 10, field.Type().Bits())
		if err != nil {
			return err
		}
		field.SetInt(value)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		value, err := strconv.ParseUint(raw[0], 10, field.Type().Bits())
		if err != nil {
			return err
		}
		field.SetUint(value)
	case reflect.Float32, reflect.Float64:
		value, err := strconv.ParseFloat(raw[0], field.Type().Bits())
		if err != nil {
			return err
		}
		field.SetFloat(value)
	case reflect.Slice:
		values := reflect.MakeSlice(field.Type(), 0, len(raw))
		for _, item := range raw {
			element := reflect.New(field.Type().Elem()).Elem()
			if err := setScalar(element, []string{item}); err != nil {
				return err
			}
			values = reflect.Append(values, element)
		}
		field.Set(values)
	default:
		return fmt.Errorf("httpx: source value cannot be assigned to %s", field.Type())
	}
	return nil
}

func jsonName(field reflect.StructField) string {
	name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
	if name == "" {
		return field.Name
	}
	return name
}

func caseInsensitive(byName map[string]int, key string) (int, bool) {
	for name, index := range byName {
		if strings.EqualFold(name, key) {
			return index, true
		}
	}
	return 0, false
}

// invalidValue reports a source value that does not parse as the field's type.
func invalidValue(name string, field reflect.Value) *Problem {
	return invalidRequest().
		WithDetail("A request field has the wrong type.").
		WithFieldProblems(FieldProblem{
			Field:   name,
			Code:    "INVALID_VALUE",
			Message: "httpx.invalid_type",
			Detail:  "The value cannot be read as " + field.Type().String() + ".",
		})
}

// fieldProblem converts one field's decoding failure into a 400 problem.
func fieldProblem(name string, err error) *Problem {
	if typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		field := name
		if typeErr.Field != "" && typeErr.Field != name {
			field = name + "." + typeErr.Field
		}
		return invalidRequest().
			WithDetail("A request field has the wrong type.").
			WithFieldProblems(FieldProblem{
				Field:   field,
				Code:    "INVALID_TYPE",
				Message: "httpx.invalid_type",
				Detail:  "The field has the wrong type.",
			})
	}
	return invalidRequest().
		WithDetail("A request field could not be decoded.").
		WithFieldProblems(FieldProblem{
			Field:   name,
			Code:    "INVALID_VALUE",
			Message: "httpx.invalid_value",
			Detail:  "The field could not be decoded.",
		})
}

// decodeProblem converts a decoding failure into a 400 or 413 problem with a
// stable code and no internal error text. Field-level entries name what could
// not be decoded and are never filled with the offending value.
func decodeProblem(err error) *Problem {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return NewProblem(http.StatusRequestEntityTooLarge, "REQUEST_ENTITY_TOO_LARGE", "Request Entity Too Large").
			WithDetail("The request body exceeds the configured limit.").
			WithFieldProblems(FieldProblem{
				Field:   "body",
				Code:    "TOO_LARGE",
				Message: "httpx.too_large",
				Detail:  "The request body exceeds the configured limit.",
			})
	}

	if errors.Is(err, errTrailingData) {
		return invalidRequest().
			WithDetail("The request body must contain exactly one JSON value.").
			WithFieldProblems(FieldProblem{
				Field:   "body",
				Code:    "TRAILING_DATA",
				Message: "httpx.invalid_json",
				Detail:  "The request body must contain exactly one JSON value.",
			})
	}

	if typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		field := typeErr.Field
		if field == "" {
			field = "body"
		}
		return invalidRequest().
			WithDetail("A request field has the wrong type.").
			WithFieldProblems(FieldProblem{
				Field:   field,
				Code:    "INVALID_TYPE",
				Message: "httpx.invalid_type",
				Detail:  "The field has the wrong type.",
			})
	}

	if _, ok := errors.AsType[*json.SyntaxError](err); ok {
		return invalidRequest().
			WithDetail("The request body is not valid JSON.").
			WithFieldProblems(FieldProblem{
				Field:   "body",
				Code:    "INVALID_JSON",
				Message: "httpx.invalid_json",
				Detail:  "The request body is not valid JSON.",
			})
	}

	if field, ok := unknownField(err); ok {
		return invalidRequest().
			WithDetail("The request body contains a field this endpoint does not accept.").
			WithFieldProblems(FieldProblem{
				Field:   field,
				Code:    "UNKNOWN_FIELD",
				Message: "httpx.unknown_field",
				Detail:  "The field is not part of the request DTO.",
			})
	}

	return invalidRequest().
		WithDetail("The request body could not be decoded.").
		WithFieldProblems(FieldProblem{
			Field:   "body",
			Code:    "INVALID_JSON",
			Message: "httpx.invalid_json",
			Detail:  "The request body could not be decoded.",
		})
}

func invalidRequest() *Problem {
	return NewProblem(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request")
}

// validationProblem maps every validator violation to one field entry. The
// mapping copies the path, rule, message key and rule text; the value that
// failed is never copied.
func validationProblem(violations validator.Violations) *Problem {
	problem := NewProblem(http.StatusUnprocessableEntity, "VALIDATION_FAILED", "Validation failed").
		WithDetail("One or more fields are invalid.")
	for _, violation := range violations {
		problem = problem.WithFieldProblems(FieldProblem{
			Field:   string(violation.Path),
			Code:    violation.Rule,
			Message: string(violation.Message),
			Detail:  violation.Detail,
		})
	}
	return problem
}

// unknownField recovers the field name from encoding/json's unknown-field
// error. The standard library exposes no typed error for this case.
func unknownField(err error) (string, bool) {
	const prefix = `json: unknown field `
	message := err.Error()
	if !strings.HasPrefix(message, prefix) {
		return "", false
	}
	return strings.Trim(message[len(prefix):], `"`), true
}

// errTrailingData reports a second JSON value after the first. It carries no
// detail beyond the fact, so it is safe to render.
var errTrailingData = errors.New("httpx: unexpected data after the JSON body")

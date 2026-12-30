package httpx

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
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
// field, including a field promoted from an embedded struct. It is the
// transport half of the validator contract, which needs to distinguish a
// missing field from an explicit zero.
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
		r.validationErr = nil
		return r
	}
	if reflect.TypeFor[In]() != r.inputType {
		r.validate = nil
		r.validationErr = r.invalid("ValidateWith input type differs from the handler input")
		return r
	}
	r.validationErr = nil
	r.validate = func(value any, bindings Bindings) validator.Violations {
		return validate(*value.(*In), bindings)
	}
	return r
}

// bindRequest decodes a typed input value from path, query, header and JSON body
// sources. A non-empty JSON body must contain exactly one value.
func bindRequest[In any](route *Route, req *http.Request) (In, Bindings, error) {
	var in In
	bindings := Bindings{fields: make(map[string]Presence)}
	query, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return in, bindings, invalidRequest().WithDetail("The request query is malformed.").
			WithFieldProblems(FieldProblem{Field: "query", Code: "INVALID_VALUE", Message: "httpx.invalid_value"})
	}
	value := reflect.ValueOf(&in).Elem()
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			value.Set(reflect.New(value.Type().Elem()))
		}
		value = value.Elem()
	}
	body, err := readRequestBody(req)
	if err != nil {
		return in, bindings, err
	}
	if value.Kind() != reflect.Struct {
		err := decodeNonStruct(body, &in)
		return in, bindings, err
	}

	for _, field := range route.fields {
		if field.source == SourceMultipart {
			return in, bindings, NewProblem(http.StatusNotImplemented, "NOT_IMPLEMENTED", "Not Implemented").
				WithDetail("Multipart request binding is not part of this release.")
		}
	}
	if err := route.body.bind(body, value, &bindings); err != nil {
		return in, bindings, err
	}
	if err := bindPathQueryHeader(value, route.fields, req, query, &bindings); err != nil {
		return in, bindings, err
	}
	return in, bindings, nil
}

func bindPathQueryHeader(value reflect.Value, fields []fieldBinding, req *http.Request, query url.Values, bindings *Bindings) error {
	for _, field := range fields {
		var values []string
		switch field.source {
		case SourcePath:
			raw := req.PathValue(field.name)
			if raw != "" {
				values = []string{raw}
			}
		case SourceQuery:
			values = query[field.name]
		case SourceHeader:
			values = req.Header.Values(field.name)
		}
		if len(values) == 0 {
			continue
		}
		target, err := resolveField(value, field.index)
		if err != nil || !target.CanSet() {
			return unsettableField(field.name)
		}
		bindings.fields[field.name] = PresencePresent
		if !canBindScalar(target.Type()) {
			return invalidValue(field.name, target)
		}
		if err := setScalar(target, values); err != nil {
			return invalidValue(field.name, target)
		}
	}
	return nil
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

func invalidRequest() *Problem {
	return NewProblem(http.StatusBadRequest, "INVALID_REQUEST", "Invalid request")
}

// validationProblem maps every validator violation to one field entry. The
// mapping copies the path, rule, message key and rule detail verbatim. Rule
// detail supplied by the validator can contain the rejected value.
func validationProblem(violations validator.Violations) *Problem {
	problem := NewProblem(http.StatusUnprocessableEntity, "VALIDATION_FAILED", "Validation failed").
		WithDetail("One or more fields are invalid.")
	for _, violation := range violations {
		problem.Errors = append(problem.Errors, FieldProblem{
			Field:   string(violation.Path),
			Code:    violation.Rule,
			Message: string(violation.Message),
			Detail:  violation.Detail,
		})
	}
	return problem
}

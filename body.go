package httpx

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

var requestJSON = json.JoinOptions(jsonv1.DefaultOptionsV1(), jsonv1.ReportErrorsWithLegacySemantics(false),
	json.MatchCaseInsensitiveNames(false), json.RejectUnknownMembers(true), jsontext.AllowDuplicateNames(false))

func readRequestBody(req *http.Request) ([]byte, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	body, err := io.ReadAll(req.Body)
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		const detail = "The request body exceeds the configured limit."
		return nil, NewProblem(http.StatusRequestEntityTooLarge, "REQUEST_ENTITY_TOO_LARGE", "Request Entity Too Large").
			WithDetail(detail).WithFieldProblems(FieldProblem{Field: "body", Code: "TOO_LARGE", Message: "httpx.too_large", Detail: detail})
	}
	if err != nil {
		return nil, jsonProblem("INVALID_JSON", "The request body could not be decoded.")
	}
	if len(body) != 0 {
		mediaType, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		isJSON := mediaType == "application/json" || strings.Contains(mediaType, "/") && strings.HasSuffix(mediaType, "+json")
		if err != nil || !isJSON {
			return nil, NewProblem(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Unsupported Media Type").
				WithDetail("A request body requires an application/json or +json content type.")
		}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, nil
	}
	return body, nil
}

// bodyShape projects only JSON fields into the type handed to the decoder.
// Pointers keep the decoder from invoking a field's custom method for null.
type bodyShape struct {
	typ    reflect.Type
	byName map[string]int
	fields []fieldBinding
}

func describeBody(t reflect.Type, fields []fieldBinding) bodyShape {
	shape := bodyShape{byName: make(map[string]int)}
	var projection []reflect.StructField
	for _, field := range fields {
		if field.source != SourceBody {
			continue
		}
		f := t.FieldByIndex(field.index)
		_, options, hasOptions := strings.Cut(f.Tag.Get("json"), ",")
		tag := field.name
		if hasOptions {
			tag += "," + options
		}
		i, exists := shape.byName[field.name]
		if !exists {
			i = len(shape.fields)
			shape.byName[field.name] = i
			shape.fields = append(shape.fields, field)
			projection = append(projection, reflect.StructField{})
		}
		shape.fields[i] = field
		projection[i] = reflect.StructField{
			Name: "Field" + strconv.Itoa(i),
			Type: reflect.PointerTo(f.Type),
			Tag:  reflect.StructTag("json:" + strconv.Quote(tag)),
		}
	}
	shape.typ = reflect.StructOf(projection)
	return shape
}

func (shape bodyShape) bind(body []byte, target reflect.Value, bindings *Bindings) error {
	if len(body) == 0 {
		return nil
	}
	dec := jsontext.NewDecoder(bytes.NewReader(body), requestJSON)
	switch kind := dec.PeekKind(); kind {
	case '{':
		if _, err := dec.ReadToken(); err != nil {
			return invalidJSON()
		}
	default:
		if err := dec.SkipValue(); err != nil || !errors.Is(dec.SkipValue(), io.EOF) {
			return invalidJSON()
		}
		if kind == 'n' {
			return nil
		}
		return fieldJSONProblem("body", "INVALID_TYPE", "httpx.invalid_type", "A request field has the wrong type.", "The field has the wrong type.")
	}
	const maxUnknown = 20
	var unknown []string
	more := false
	for dec.PeekKind() != '}' {
		token, err := dec.ReadToken()
		if err != nil {
			return invalidJSON()
		}
		name := token.String()
		if i, ok := shape.byName[name]; ok {
			presence := PresencePresent
			if dec.PeekKind() == 'n' {
				presence = PresenceNull
			}
			bindings.fields[shape.fields[i].name] = presence
		} else if len(unknown) < maxUnknown {
			unknown = append(unknown, name)
		} else {
			more = true
		}
		if err := dec.SkipValue(); err != nil {
			return invalidJSON()
		}
	}
	if _, err := dec.ReadToken(); err != nil || !errors.Is(dec.SkipValue(), io.EOF) {
		return invalidJSON()
	}
	if len(unknown) != 0 {
		slices.Sort(unknown)
		detail := "The request body contains fields this endpoint does not accept."
		if more {
			detail += " There are more unknown fields than listed."
		}
		problem := invalidRequest().WithDetail(detail)
		for _, name := range unknown {
			problem.Errors = append(problem.Errors, unknownJSONField(name))
		}
		return problem
	}

	projected := reflect.New(shape.typ)
	if err := json.Unmarshal(body, projected.Interface(), requestJSON); err != nil {
		return decodeProblem(err, true)
	}
	for i, field := range shape.fields {
		switch bindings.Presence(field.name) {
		case PresencePresent, PresenceNull:
			dest, err := resolveField(target, field.index)
			if err != nil || !dest.CanSet() {
				return unsettableField(field.name)
			}
			if value := projected.Elem().Field(i); !value.IsNil() {
				dest.Set(value.Elem())
			}
		}
	}
	return nil
}

func decodeNonStruct(body []byte, out any) error {
	if len(body) == 0 {
		return nil
	}
	dec := jsontext.NewDecoder(bytes.NewReader(body), requestJSON)
	if err := json.UnmarshalDecode(dec, out); err != nil {
		return decodeProblem(err, false)
	}
	if !errors.Is(dec.SkipValue(), io.EOF) {
		return jsonProblem("TRAILING_DATA", "The request body must contain exactly one JSON value.")
	}
	return nil
}

func decodeProblem(err error, structBody bool) *Problem {
	semantic, ok := errors.AsType[*json.SemanticError](err)
	if !ok {
		return invalidJSON()
	}
	path := strings.Join(slices.Collect(semantic.JSONPointer.Tokens()), ".")
	if errors.Is(err, json.ErrUnknownName) {
		return invalidRequest().WithDetail("The request body contains a field this endpoint does not accept.").
			WithFieldProblems(unknownJSONField(path))
	}
	if path == "" {
		path = "body"
	}
	if old, ok := errors.AsType[*jsonv1.UnmarshalTypeError](err); ok && old.Field != "" {
		path += "." + old.Field
	}
	if semantic.Err == nil || errors.Is(err, strconv.ErrRange) || semantic.JSONValue != nil {
		return fieldJSONProblem(path, "INVALID_TYPE", "httpx.invalid_type", "A request field has the wrong type.", "The field has the wrong type.")
	}
	if structBody {
		return fieldJSONProblem(path, "INVALID_VALUE", "httpx.invalid_value", "A request field could not be decoded.", "The field could not be decoded.")
	}
	return invalidJSON()
}

func unknownJSONField(name string) FieldProblem {
	return FieldProblem{Field: name, Code: "UNKNOWN_FIELD", Message: "httpx.unknown_field", Detail: "The field is not part of the request DTO."}
}

func fieldJSONProblem(field, code, message, detail, fieldDetail string) *Problem {
	return invalidRequest().WithDetail(detail).
		WithFieldProblems(FieldProblem{Field: field, Code: code, Message: message, Detail: fieldDetail})
}

func jsonProblem(code, detail string) *Problem {
	return fieldJSONProblem("body", code, "httpx.invalid_json", detail, detail)
}

func invalidJSON() *Problem {
	return jsonProblem("INVALID_JSON", "The request body is not valid JSON.")
}

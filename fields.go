package httpx

import (
	"cmp"
	"encoding"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
)

// fieldBinding records one DTO field's source and the name it answers to. Its
// index is the path through embedded structs and pointers to the field.
type fieldBinding struct {
	name   string
	index  []int
	source Source
}

type fieldCandidate struct {
	binding fieldBinding
	tagged  bool
}

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	jsonDecoderType     = reflect.TypeFor[jsonv2.UnmarshalerFrom]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	errUnsettableField  = errors.New("httpx: request field cannot be set")
)

// describeFields discovers a DTO's bindable fields. Embedded structs without
// their own JSON name are flattened following encoding/json's field rules:
// names, depth, tag precedence and conflicts. An embedded type with its own
// UnmarshalJSON or UnmarshalText, or with its own JSON name, stays one field.
// A field with no source tag participates in the JSON body.
func describeFields(t reflect.Type) []fieldBinding {
	if !hasAnonymousField(t) {
		return describePlainFields(t)
	}

	uploadType := reflect.TypeFor[Upload]()
	uploadSliceType := reflect.SliceOf(uploadType)

	type fieldNode struct {
		typ   reflect.Type
		index []int
	}

	current := []fieldNode{}
	next := []fieldNode{{typ: t}}
	var count, nextCount map[reflect.Type]int
	visited := make(map[reflect.Type]bool)
	candidates := make([]fieldCandidate, 0, t.NumField())

	for len(next) > 0 {
		current, next = next, current[:0]
		count, nextCount = nextCount, make(map[reflect.Type]int)

		for _, node := range current {
			if visited[node.typ] {
				continue
			}
			visited[node.typ] = true

			for i := 0; i < node.typ.NumField(); i++ {
				field := node.typ.Field(i)
				if field.Anonymous {
					embedded := field.Type
					if embedded.Kind() == reflect.Pointer {
						embedded = embedded.Elem()
					}
					if !field.IsExported() && embedded.Kind() != reflect.Struct {
						continue
					}
				} else if !field.IsExported() {
					continue
				}

				index := make([]int, len(node.index)+1)
				copy(index, node.index)
				index[len(node.index)] = i

				add := func(name string, source Source, tagged bool) {
					candidates = append(candidates, fieldCandidate{
						binding: fieldBinding{name: name, index: index, source: source},
						tagged:  tagged,
					})
					if count[node.typ] > 1 {
						candidates = append(candidates, candidates[len(candidates)-1])
					}
				}

				switch {
				case field.Type == uploadType || field.Type == uploadSliceType:
					add(field.Name, SourceMultipart, false)
					continue
				case field.Tag.Get("path") != "":
					add(field.Tag.Get("path"), SourcePath, true)
					continue
				case field.Tag.Get("query") != "":
					add(field.Tag.Get("query"), SourceQuery, true)
					continue
				case field.Tag.Get("header") != "":
					add(field.Tag.Get("header"), SourceHeader, true)
					continue
				}

				jsonTag := field.Tag.Get("json")
				if jsonTag == "-" {
					continue
				}
				name := ""
				if rawName, _, _ := strings.Cut(jsonTag, ","); isValidTagName(rawName) {
					name = rawName
				}
				tagged := name != ""

				if field.Anonymous && name == "" && !hasCustomUnmarshaler(field.Type) {
					embedded := field.Type
					if embedded.Kind() == reflect.Pointer {
						embedded = embedded.Elem()
					}
					if embedded.Kind() == reflect.Struct {
						nextCount[embedded]++
						if nextCount[embedded] == 1 {
							next = append(next, fieldNode{typ: embedded, index: index})
						}
						continue
					}
				}
				if name == "" {
					name = field.Name
				}
				add(name, SourceBody, tagged)
			}
		}
	}

	slices.SortFunc(candidates, func(a, b fieldCandidate) int {
		if c := cmp.Compare(a.binding.source, b.binding.source); c != 0 {
			return c
		}
		if c := strings.Compare(a.binding.name, b.binding.name); c != 0 {
			return c
		}
		if c := cmp.Compare(len(a.binding.index), len(b.binding.index)); c != 0 {
			return c
		}
		if a.tagged != b.tagged {
			if a.tagged {
				return -1
			}
			return 1
		}
		return slices.Compare(a.binding.index, b.binding.index)
	})

	out := candidates[:0]
	for i := 0; i < len(candidates); {
		j := i + 1
		for j < len(candidates) && candidates[j].binding.source == candidates[i].binding.source && candidates[j].binding.name == candidates[i].binding.name {
			j++
		}
		if j-i == 1 {
			out = append(out, candidates[i])
		} else {
			first, second := candidates[i], candidates[i+1]
			if len(first.binding.index) != len(second.binding.index) || first.tagged != second.tagged {
				out = append(out, first)
			}
		}
		i = j
	}

	fields := make([]fieldBinding, len(out))
	for i, candidate := range out {
		fields[i] = candidate.binding
	}
	slices.SortFunc(fields, func(a, b fieldBinding) int {
		return slices.Compare(a.index, b.index)
	})
	return fields
}

func hasAnonymousField(t reflect.Type) bool {
	for field := range t.Fields() {
		if field.Anonymous {
			return true
		}
	}
	return false
}

// describePlainFields keeps the behavior of structs without embedding unchanged.
func describePlainFields(t reflect.Type) []fieldBinding {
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
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "" {
				name = field.Name
			}
			binding.name = name
		}
		fields = append(fields, binding)
	}
	return fields
}

func hasCustomUnmarshaler(t reflect.Type) bool {
	if t.Kind() != reflect.Pointer {
		t = reflect.PointerTo(t) // Its method set includes the value's methods.
	}
	return t.Implements(jsonUnmarshalerType) || t.Implements(jsonDecoderType) || t.Implements(textUnmarshalerType)
}

// checkJSONTags reports the first struct whose json tags the decoder refuses.
// Without it, each request with that struct would be answered with a 400.
func checkJSONTags(t reflect.Type, seen map[reflect.Type]bool) error {
	if seen[t] || hasCustomUnmarshaler(t) {
		return nil
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return checkJSONTags(t.Elem(), seen)
	case reflect.Struct:
		if err := jsonv2.Unmarshal([]byte("{}"), reflect.New(t).Interface(), requestJSON); err != nil {
			return err
		}
		for field := range t.Fields() {
			if !field.IsExported() && !field.Anonymous || field.Tag.Get("json") == "-" {
				continue
			}
			if err := checkJSONTags(field.Type, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

// isValidTagName follows encoding/json's JSON tag-name rule.
func isValidTagName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", r):
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			return false
		}
	}
	return true
}

// resolveField walks to a bindable field, allocating nil embedded pointers
// only on the way to a field the request actually supplied.
func resolveField(root reflect.Value, index []int) (reflect.Value, error) {
	value := root
	for _, fieldIndex := range index {
		for value.Kind() == reflect.Pointer {
			if value.IsNil() {
				if !value.CanSet() {
					return reflect.Value{}, errUnsettableField
				}
				value.Set(reflect.New(value.Type().Elem()))
			}
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			return reflect.Value{}, errUnsettableField
		}
		value = value.Field(fieldIndex)
	}
	return value, nil
}

func unsettableField(name string) *Problem {
	return invalidRequest().
		WithDetail("A request field could not be decoded.").
		WithFieldProblems(FieldProblem{
			Field:   name,
			Code:    "INVALID_VALUE",
			Message: "httpx.invalid_value",
			Detail:  "The field cannot be set.",
		})
}

func (r *Route) validateBindings() []error {
	if r.inputType == nil {
		return nil
	}
	t := r.inputType
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	_, path, _ := strings.Cut(r.pattern, "/")
	names := make(map[string]Source, len(r.fields))
	var errs []error
	body := r.body.typ
	if body == nil {
		body = t
	}
	if err := checkJSONTags(body, make(map[reflect.Type]bool)); err != nil {
		errs = append(errs, r.invalid(err.Error()))
	}
	for _, field := range r.fields {
		name := field.name
		if other, ok := names[name]; ok && other != field.source {
			errs = append(errs, r.invalid(fmt.Sprintf("binding name %q is used by %s and %s", name, other, field.source)))
		}
		names[name] = field.source
		switch field.source {
		case SourcePath:
			if !slices.ContainsFunc(strings.Split(path, "/"), func(segment string) bool {
				return segment == "{"+name+"}" || segment == "{"+name+"...}"
			}) {
				errs = append(errs, r.invalid(fmt.Sprintf("path field %q is missing from the pattern", name)))
			}
			fallthrough
		case SourceQuery, SourceHeader:
			typ := t.FieldByIndex(field.index).Type
			if !canBindScalar(typ) {
				errs = append(errs, r.invalid(fmt.Sprintf("%s field %q cannot bind %s", field.source, name, typ)))
			}
		}
	}
	return errs
}

func canBindScalar(t reflect.Type) bool {
	var seen []reflect.Type
	for t.Kind() == reflect.Slice {
		if slices.Contains(seen, t) {
			return false
		}
		seen = append(seen, t)
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return t == reflect.TypeFor[time.Time]()
	}
}

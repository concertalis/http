package httpx

import (
	"net/http"
	"reflect"
	"slices"
)

// Source names a request part a typed input field is decoded from.
type Source uint8

const (
	// SourcePath is a path segment.
	SourcePath Source = iota + 1
	// SourceQuery is a query parameter.
	SourceQuery
	// SourceHeader is a request header.
	SourceHeader
	// SourceBody is the JSON body.
	SourceBody
	// SourceMultipart is a multipart upload.
	SourceMultipart
)

// String renders the source name used in a descriptor.
func (s Source) String() string {
	switch s {
	case SourcePath:
		return "path"
	case SourceQuery:
		return "query"
	case SourceHeader:
		return "header"
	case SourceBody:
		return "body"
	case SourceMultipart:
		return "multipart"
	default:
		return "unknown"
	}
}

// SourceRange is the source location of a route, when statically known. A zero
// value means "not statically located" and never "verified".
type SourceRange struct {
	File        string
	StartLine   uint32
	StartColumn uint32
	EndLine     uint32
	EndColumn   uint32
}

// RequestDescriptor describes a route's typed input.
type RequestDescriptor struct {
	DTO          string
	Sources      []Source
	ContentTypes []string
}

// ResponseDescriptor describes a route's typed output.
type ResponseDescriptor struct {
	DTO          string
	ErrorSchema  string
	Statuses     []int
	ContentTypes []string
}

// RouteDescriptor is the static description exported to the intelligence graph
// as a route node. It is a claim made at registration, not a proof of runtime
// behavior.
type RouteDescriptor struct {
	Response      ResponseDescriptor
	Name          string
	Method        string
	Pattern       string
	Handler       string
	RatePolicy    string
	Request       RequestDescriptor
	Permissions   []string
	Middleware    []string
	Source        SourceRange
	SchemaVersion uint32
}

// describeRequest records the input DTO's Go type name, the sources its fields
// declare and the content types those sources imply.
func describeRequest[In any]() RequestDescriptor {
	t := reflect.TypeFor[In]()
	sources := requestSources(t)
	contentTypes := make([]string, 0, 1)
	switch {
	case slices.Contains(sources, SourceMultipart):
		contentTypes = append(contentTypes, "multipart/form-data")
	case slices.Contains(sources, SourceBody):
		contentTypes = append(contentTypes, "application/json")
	}
	return RequestDescriptor{
		DTO:          typeName(t),
		Sources:      sources,
		ContentTypes: contentTypes,
	}
}

// describeResponse records the output DTO's Go type name and content types. An
// output that implements Response controls its own status and body, so it has no
// DTO reference and no content type declared here.
func describeResponse[Out any]() ResponseDescriptor {
	t := reflect.TypeFor[Out]()
	descriptor := ResponseDescriptor{
		ErrorSchema: "application/problem+json",
	}
	if t.Implements(reflect.TypeFor[Response]()) {
		switch t {
		case reflect.TypeFor[*NoContentResponse]():
			descriptor.Statuses = []int{http.StatusNoContent}
		case reflect.TypeFor[*RedirectResponse]():
			descriptor.Statuses = []int{http.StatusFound}
		case reflect.TypeFor[*SSEResponse](), reflect.TypeFor[*JSONResponse](),
			reflect.TypeFor[*HTMLResponse](), reflect.TypeFor[*StreamResponse]():
			descriptor.Statuses = []int{http.StatusOK}
		}
		return descriptor
	}
	descriptor.Statuses = []int{http.StatusOK}
	descriptor.DTO = typeName(t)
	descriptor.ContentTypes = []string{"application/json"}
	return descriptor
}

// typeName renders a type the way a descriptor names it. An interface or a
// missing type has no name to record.
func typeName(t reflect.Type) string {
	if t == nil || t.Kind() == reflect.Interface {
		return ""
	}
	return t.String()
}

// requestSources reports the set of sources a DTO's fields use, in the fixed
// order path, query, header, body, multipart.
func requestSources(t reflect.Type) []Source {
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		// Every non-struct input, including maps, slices and json.RawMessage,
		// is decoded from the JSON request body by bindNonStruct.
		return []Source{SourceBody}
	}

	found := make(map[Source]bool, 5)
	hasEmbedded := false
	for field := range t.Fields() {
		if field.Anonymous {
			hasEmbedded = true
			break
		}
	}
	if hasEmbedded {
		for _, field := range describeFields(t) {
			found[field.source] = true
		}
	} else {
		uploadType := reflect.TypeFor[Upload]()
		for field := range t.Fields() {
			if field.Type == uploadType || field.Type == reflect.SliceOf(uploadType) {
				found[SourceMultipart] = true
				continue
			}
			switch {
			case field.Tag.Get("path") != "":
				found[SourcePath] = true
			case field.Tag.Get("query") != "":
				found[SourceQuery] = true
			case field.Tag.Get("header") != "":
				found[SourceHeader] = true
			case field.Tag.Get("json") == "-":
				// An explicitly ignored field carries no source.
			default:
				found[SourceBody] = true
			}
		}
	}
	order := []Source{SourcePath, SourceQuery, SourceHeader, SourceBody, SourceMultipart}
	out := make([]Source, 0, len(found))
	for _, source := range order {
		if found[source] {
			out = append(out, source)
		}
	}
	return out
}

func (d RequestDescriptor) clone() RequestDescriptor {
	d.Sources = slices.Clone(d.Sources)
	d.ContentTypes = slices.Clone(d.ContentTypes)
	return d
}

func (d ResponseDescriptor) clone() ResponseDescriptor {
	d.Statuses = slices.Clone(d.Statuses)
	d.ContentTypes = slices.Clone(d.ContentTypes)
	return d
}

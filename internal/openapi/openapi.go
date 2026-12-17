// Package openapi derives OpenAPI 3.1 (JSON Schema) descriptions from Go types.
// It reads the json tags like encoding/json does, and three more:
//
//	doc:"..."        the description
//	enum:"name"      the allowed values, from Generator.Enums[name] (for a slice: of its items)
//	required:"true"  the field must be present
package openapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"
)

// Object is a JSON object that keeps its keys in order, so the generated file reads well and diffs cleanly.
type Object []field

type field struct {
	key   string
	value any
}

// O builds an Object from key, value pairs.
func O(kv ...any) Object {
	o := make(Object, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		o = append(o, field{kv[i].(string), kv[i+1]})
	}
	return o
}

// Set replaces the value of key, or appends it.
func (o Object) Set(key string, v any) Object {
	for i := range o {
		if o[i].key == key {
			o[i].value = v
			return o
		}
	}
	return append(o, field{key, v})
}

func (o Object) Get(key string) any {
	for _, f := range o {
		if f.key == key {
			return f.value
		}
	}
	return nil
}

func (o Object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		for j, v := range []any{f.key, f.value} {
			e := json.NewEncoder(&b)
			e.SetEscapeHTML(false)
			if err := e.Encode(v); err != nil {
				return nil, err
			}
			b.Truncate(b.Len() - 1) // Encode adds a newline
			if j == 0 {
				b.WriteByte(':')
			}
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

type Generator struct {
	Enums  map[string][]any
	Closed map[reflect.Type]bool   // these structs refuse unknown fields: additionalProperties false
	Names  map[reflect.Type]string // schema names; by default the type name, capitalized
	defs   map[string]Object
	names  map[reflect.Type]string
}

// Schema returns the schema of v's type. Named structs become $refs to Definitions.
func (g *Generator) Schema(v any) Object { return g.of(reflect.TypeOf(v)) }

// Definitions are the named structs met so far, for components.schemas.
func (g *Generator) Definitions() map[string]Object { return g.defs }

var timeType = reflect.TypeFor[time.Time]()

func (g *Generator) of(t reflect.Type) Object {
	if t == timeType {
		return O("type", "string", "format", "date-time")
	}
	switch t.Kind() {
	case reflect.Pointer:
		return g.of(t.Elem())
	case reflect.String:
		return O("type", "string")
	case reflect.Bool:
		return O("type", "boolean")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return O("type", "integer")
	case reflect.Float32, reflect.Float64:
		return O("type", "number")
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return O("type", "string", "contentEncoding", "base64")
		}
		return O("type", "array", "items", g.of(t.Elem()))
	case reflect.Map:
		return O("type", "object", "additionalProperties", g.of(t.Elem()))
	case reflect.Interface:
		return O()
	case reflect.Struct:
		return g.object(t)
	}
	panic(fmt.Sprintf("openapi: no schema for %v", t))
}

func (g *Generator) object(t reflect.Type) Object {
	if g.names == nil {
		g.names, g.defs = map[reflect.Type]string{}, map[string]Object{}
	}
	if t.Name() == "" {
		return g.properties(t) // an anonymous struct is written in place
	}
	name, seen := g.names[t]
	if !seen {
		if name = g.Names[t]; name == "" {
			r := []rune(t.Name())
			r[0] = unicode.ToUpper(r[0])
			name = string(r)
		}
		for other, n := range g.names {
			if n == name {
				panic(fmt.Sprintf("openapi: %v and %v are both called %s; set Names", t, other, name))
			}
		}
		g.names[t] = name // before the fields, so a type may refer to itself
		g.defs[name] = g.properties(t)
	}
	return O("$ref", "#/components/schemas/"+name)
}

func (g *Generator) properties(t reflect.Type) Object {
	props, required := Object{}, []string{}
	g.fields(t, &props, &required)
	s := O("type", "object")
	if len(required) > 0 {
		s = s.Set("required", required)
	}
	if g.Closed[t] {
		s = s.Set("additionalProperties", false)
	}
	return s.Set("properties", props)
}

func (g *Generator) fields(t reflect.Type, props *Object, required *[]string) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" || !f.IsExported() && !f.Anonymous {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		ft := f.Type
		if f.Anonymous && name == "" {
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				g.fields(ft, props, required) // embedded: its fields are promoted, as encoding/json does
				continue
			}
		}
		if name == "" {
			name = f.Name
		}
		s := g.of(ft)
		if e := f.Tag.Get("enum"); e != "" {
			vals, ok := g.Enums[e]
			if !ok {
				panic("openapi: no enum " + e)
			}
			if items, ok := s.Get("items").(Object); ok && ft.Kind() == reflect.Slice {
				s = s.Set("items", append(Object{}, items...).Set("enum", vals))
			} else {
				s = s.Set("enum", vals)
			}
		}
		// A nil pointer without omitempty is written as null.
		if ft.Kind() == reflect.Pointer && !strings.Contains(opts, "omitempty") {
			if typ, ok := s.Get("type").(string); ok {
				s = s.Set("type", []string{typ, "null"})
			}
		}
		if d := f.Tag.Get("doc"); d != "" {
			s = s.Set("description", d)
		}
		if f.Tag.Get("required") == "true" {
			*required = append(*required, name)
		}
		*props = props.Set(name, s)
	}
}

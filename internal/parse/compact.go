package parse

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// Compact renders a result for storage. A field that holds its zero value
// (false, 0, "", null, an empty list or object) is left out, and so is raw
// when it equals known, the name the storing row already holds. Expand
// reads it back to the same Result: nothing a reader of the struct can see
// is lost, and a row costs a fraction of the full rendering, most of whose
// sixty fields are empty for any one name.
func (r Result) Compact(known string) string {
	fields := compactFields()
	v := reflect.ValueOf(r)
	buf := make([]byte, 0, 256)
	buf = append(buf, '{')
	for _, f := range fields {
		fv := v.Field(f.index)
		switch fv.Kind() {
		case reflect.Slice, reflect.Map:
			if fv.Len() == 0 {
				continue
			}
		default:
			if fv.IsZero() {
				continue
			}
		}
		if f.name == "raw" && known != "" && r.Raw == known {
			continue
		}
		val, err := json.Marshal(fv.Interface())
		if err != nil {
			return "{}"
		}
		if len(buf) > 1 {
			buf = append(buf, ',')
		}
		buf = append(buf, f.key...)
		buf = append(buf, val...)
	}
	return string(append(buf, '}'))
}

type compactField struct {
	index int
	name  string
	key   string // the quoted name and the colon
}

var compactFields = sync.OnceValue(func() []compactField {
	var out []compactField
	t := reflect.TypeOf(Result{})
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, compactField{index: i, name: name, key: strconv.Quote(name) + ":"})
	}
	return out
})

// Expand reads a stored result: what Compact wrote, or the full rendering
// of an older row. known is the name the row holds; it becomes Raw when
// the stored text has none.
func Expand(text, known string) (Result, error) {
	var r Result
	if text == "" {
		text = "{}"
	}
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		return Result{}, err
	}
	if r.Raw == "" {
		r.Raw = known
	}
	return r, nil
}

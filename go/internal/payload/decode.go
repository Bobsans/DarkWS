// Package payload keeps request binding and typed response decoding consistent.
package payload

import (
	"bytes"
	"encoding/json"
	"reflect"
)

// Decode accepts an omitted argument for nil-capable Go types. A caller that
// requires a response must check for a missing field before calling Decode.
func Decode[T any](raw json.RawMessage, dst *T) error {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		typ := reflect.TypeFor[T]()
		switch typ.Kind() {
		case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice:
			if len(raw) == 0 {
				var zero T
				*dst = zero
				return nil
			}
		default:
			// A custom decoder can define its own representation of explicit null.
			if _, custom := any(dst).(json.Unmarshaler); len(raw) == 0 || !custom {
				return &json.UnmarshalTypeError{Value: "null", Type: typ}
			}
		}
	}
	return json.Unmarshal(raw, dst)
}

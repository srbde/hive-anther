package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"unicode/utf8"
)

// literalEscapes are the characters encoding/json may escape that hived must get as they
// are. A json.Marshaler such as transaction.Transaction escapes <, > and & even with HTML
// escaping off, and the line and paragraph separators are escaped whatever the setting.
var literalEscapes = map[string]string{
	"u0026": "&", "u003c": "<", "u003e": ">", "u2028": "\u2028", "u2029": "\u2029",
}

var rawMessageType = reflect.TypeOf(json.RawMessage(nil))

// checkUTF8 rejects invalid UTF-8 strings before or after encoding/json runs: Go 1.25+
// replaces invalid UTF-8 with literal U+FFFD bytes instead of \ufffd, which would otherwise
// slip past the \u escape check and corrupt the signed payload sent to hived.
func checkUTF8(v reflect.Value) error {
	if !v.IsValid() {
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) {
			return errors.New("request holds invalid UTF-8, which hived would misread: strings must be UTF-8, without control characters other than tab, newline and return")
		}
	case reflect.Interface, reflect.Pointer:
		if !v.IsNil() {
			return checkUTF8(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		if v.Type() == rawMessageType {
			if !utf8.Valid(v.Bytes()) {
				return errors.New("request holds invalid UTF-8, which hived would misread: strings must be UTF-8, without control characters other than tab, newline and return")
			}
			return nil
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return nil
		}
		for i := range v.Len() {
			if err := checkUTF8(v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if err := checkUTF8(iter.Key()); err != nil {
				return err
			}
			if err := checkUTF8(iter.Value()); err != nil {
				return err
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if err := checkUTF8(v.Field(i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// encodeRequest is json.Marshal with as few \u escapes as encoding/json allows. hived's
// JSON parser knows only the \t, \n, \r and \\ escapes and takes any other escaped
// character as it stands, so that \u003c arrives as "u003c" and a signature over "<"
// no longer matches.
//
// A request that still holds a \u, \b or \f escape is an error: it has a control character
// other than tab, newline and return, or bytes that are not UTF-8, and hived would read
// something else. (hived would take a control character sent raw, but that is not JSON.)
func encodeRequest(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	if err := checkUTF8(reflect.ValueOf(v)); err != nil {
		return nil, err
	}
	data := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			out = append(out, data[i])
			continue
		}
		if literal, ok := literalEscapes[string(data[i+1:min(i+6, len(data))])]; ok {
			out, i = append(out, literal...), i+5
			continue
		}
		if c := data[i+1]; c == 'u' || c == 'b' || c == 'f' {
			escape := data[i : i+2]
			if c == 'u' {
				escape = data[i:min(i+6, len(data))]
			}
			return nil, fmt.Errorf("request holds %s, which hived would misread: strings must be UTF-8, without control characters other than tab, newline and return", escape)
		}
		// Taken in pairs, so that an escaped backslash does not start another.
		out, i = append(out, data[i], data[i+1]), i+1
	}
	return out, nil
}

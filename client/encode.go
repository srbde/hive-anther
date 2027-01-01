package client

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// literalEscapes are the characters encoding/json may escape that hived must get as they
// are. A json.Marshaler such as transaction.Transaction escapes <, > and & even with HTML
// escaping off, and the line and paragraph separators are escaped whatever the setting.
var literalEscapes = map[string]string{
	"u0026": "&", "u003c": "<", "u003e": ">", "u2028": "\u2028", "u2029": "\u2029",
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

package client

import (
	"bytes"
	"encoding/json"
)

// encodeRequest is json.Marshal with as few \u escapes as encoding/json allows. hived's
// JSON parser knows only the \t, \n, \r and \\ escapes and takes any other escaped
// character as it stands, so that \u003c arrives as "u003c" and a signature over "<"
// no longer matches. Control characters other than tab, newline and return still need a
// \u, \b or \f escape and cannot be sent to it.
func encodeRequest(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	data := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	// The line and paragraph separators are escaped whatever the setting.
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			out = append(out, data[i])
			continue
		}
		switch rest := data[i+1:]; {
		case bytes.HasPrefix(rest, []byte("u2028")):
			out, i = append(out, "\u2028"...), i+5
		case bytes.HasPrefix(rest, []byte("u2029")):
			out, i = append(out, "\u2029"...), i+5
		default:
			// Taken in pairs, so that an escaped backslash does not start another.
			out, i = append(out, data[i], data[i+1]), i+1
		}
	}
	return out, nil
}

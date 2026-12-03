package cloudkit

import (
	"bytes"
	"encoding/json"
	"errors"
)

// RedactedValue replaces every "value" member that RedactValues removes.
const RedactedValue = "[REDACTED]"

// RedactValues returns raw with the value of every non-null "value" member, at
// any depth, replaced by RedactedValue. Every other byte of a member value is
// kept and members stay in Apple's order.
func RedactValues(raw json.RawMessage) (json.RawMessage, error) {
	var buf bytes.Buffer
	if err := redactValues(&buf, bytes.TrimSpace(raw)); err != nil {
		return nil, errors.New("decode CloudKit response: malformed JSON")
	}
	return buf.Bytes(), nil
}

func redactValues(buf *bytes.Buffer, raw []byte) error {
	if len(raw) == 0 || (raw[0] != '{' && raw[0] != '[') {
		if !json.Valid(raw) {
			return errors.New("invalid JSON")
		}
		buf.Write(raw)
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	open, err := dec.Token()
	if err != nil {
		return err
	}
	isObject := open == json.Delim('{')
	if isObject {
		buf.WriteByte('{')
	} else {
		buf.WriteByte('[')
	}
	for i := 0; dec.More(); i++ {
		if i > 0 {
			buf.WriteByte(',')
		}
		key := ""
		if isObject {
			token, err := dec.Token()
			if err != nil {
				return err
			}
			key, _ = token.(string)
			encoded, err := json.Marshal(key)
			if err != nil {
				return err
			}
			buf.Write(encoded)
			buf.WriteByte(':')
		}
		var member json.RawMessage
		if err := dec.Decode(&member); err != nil {
			return err
		}
		if isObject && key == "value" && string(member) != "null" {
			buf.WriteString(`"` + RedactedValue + `"`)
			continue
		}
		if err := redactValues(buf, member); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if isObject {
		buf.WriteByte('}')
	} else {
		buf.WriteByte(']')
	}
	return nil
}

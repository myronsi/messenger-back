package e2ee

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

var errSignature = errors.New("invalid signature")

func decodeObject(raw json.RawMessage) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("not an object")
	}
	if dec.More() {
		return nil, errors.New("trailing data")
	}
	return obj, nil
}

func storedObject(raw json.RawMessage) ([]byte, error) {
	if bytes.IndexByte(raw, '\\') >= 0 || !utf8.Valid(raw) {
		obj, err := decodeObject(raw)
		if err != nil {
			return nil, err
		}
		return canonical(obj)
	}
	var buf bytes.Buffer
	buf.Grow(len(raw))
	if err := json.Compact(&buf, raw); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) == 0 || out[0] != '{' {
		return nil, errors.New("not an object")
	}
	return out, nil
}

func canonical(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return unescapeLineSeparators(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

func unescapeLineSeparators(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u202`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			out = append(out, b[i])
			continue
		}
		if i+5 < len(b) && b[i+1] == 'u' && string(b[i+2:i+5]) == "202" && (b[i+5] == '8' || b[i+5] == '9') {
			if b[i+5] == '8' {
				out = append(out, " "...)
			} else {
				out = append(out, " "...)
			}
			i += 5
			continue
		}
		out = append(out, b[i])
		if i+1 < len(b) {
			out = append(out, b[i+1])
			i++
		}
	}
	return out
}

func signedBytes(obj map[string]any) ([]byte, error) {
	clean := make(map[string]any, len(obj))
	for k, v := range obj {
		if k == "signatures" || k == "unsigned" {
			continue
		}
		clean[k] = v
	}
	return canonical(clean)
}

func decodeBase64(s string) ([]byte, error) {
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

func encodeBase64(b []byte) string {
	return base64.RawStdEncoding.EncodeToString(b)
}

func signatureOf(obj map[string]any, userID, keyID string) (string, bool) {
	sigs, ok := obj["signatures"].(map[string]any)
	if !ok {
		return "", false
	}
	byUser, ok := sigs[userID].(map[string]any)
	if !ok {
		return "", false
	}
	sig, ok := byUser[keyID].(string)
	return sig, ok
}

func verify(obj map[string]any, userID, keyID, publicKey string) error {
	sig, ok := signatureOf(obj, userID, keyID)
	if !ok {
		return errSignature
	}
	return verifyWith(obj, sig, publicKey)
}

func verifyWith(obj map[string]any, sig, publicKey string) error {
	pub, err := decodeBase64(publicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errSignature
	}
	raw, err := decodeBase64(sig)
	if err != nil || len(raw) != ed25519.SignatureSize {
		return errSignature
	}
	msg, err := signedBytes(obj)
	if err != nil {
		return errSignature
	}
	if !ed25519.Verify(pub, msg, raw) {
		return errSignature
	}
	return nil
}

func withoutUnsigned(obj map[string]any) map[string]any {
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		if k != "unsigned" {
			out[k] = v
		}
	}
	return out
}

func sameJSON(a, b json.RawMessage) bool {
	x, err := decodeObject(a)
	if err != nil {
		return false
	}
	y, err := decodeObject(b)
	if err != nil {
		return false
	}
	cx, err := canonical(x)
	if err != nil {
		return false
	}
	cy, err := canonical(y)
	return err == nil && bytes.Equal(cx, cy)
}

func sameSignedContent(a, b map[string]any) bool {
	x, err := signedBytes(a)
	if err != nil {
		return false
	}
	y, err := signedBytes(b)
	return err == nil && bytes.Equal(x, y)
}

func Canonical(raw json.RawMessage) ([]byte, error) {
	obj, err := decodeObject(raw)
	if err != nil {
		return nil, err
	}
	return canonical(obj)
}

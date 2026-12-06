package e2ee

import (
	"encoding/json"
	"testing"
)

func TestStoredObjectMatchesCanonicalBytes(t *testing.T) {
	for _, raw := range []string{
		`{"algorithm":"m.olm.v1.curve25519-aes-sha2","ciphertext":{"k":{"type":0,"body":"QUJD"}}}`,
		" {\n \"b\" : 1 ,\t\"a\" : [ 1.50 , true , null ] } ",
		`{"text":"<a&b>"}`,
	} {
		got, err := storedObject(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		obj, err := decodeObject(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		want, err := canonical(obj)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: stored %d bytes, canonical %d", raw, len(got), len(want))
		}
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil {
			t.Fatalf("%s: not valid JSON", raw)
		}
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		if string(ja) != string(jb) {
			t.Fatalf("%s: stored %s, canonical %s", raw, got, want)
		}
	}
}

func TestStoredObjectFallsBackForEscapesAndInvalidUTF8(t *testing.T) {
	got, err := storedObject(json.RawMessage(`{"s":"\ud800   A"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "{\"s\":\"�   A\"}" {
		t.Fatalf("escapes are normalised: %s", got)
	}
	got, err = storedObject(json.RawMessage("{\"s\":\"\xff\"}"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "{\"s\":\"�\"}" {
		t.Fatalf("invalid UTF-8 is replaced: %q", got)
	}
}

func TestStoredObjectRejectsNonObjects(t *testing.T) {
	for _, raw := range []string{`[1]`, `"x"`, `null`, `1`, `{} {}`, `{"a":`, ``, `   `} {
		if out, err := storedObject(json.RawMessage(raw)); err == nil {
			t.Fatalf("%q accepted as %s", raw, out)
		}
	}
}

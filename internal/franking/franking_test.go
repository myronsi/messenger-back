package franking

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func commit(key []byte, text string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(text))
	return mac.Sum(nil)
}

func TestStampOpensOnlyForTheFrankedMessage(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))
	old := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("o", 32)))
	k, err := Parse("k2:"+secret, []string{"k1:" + old})
	if err != nil {
		t.Fatal(err)
	}
	fk := []byte(strings.Repeat("f", FrankingKeyLen))
	at := time.Date(2026, 12, 5, 12, 0, 0, 123456789, time.UTC)
	s := k.Stamp(commit(fk, "hello"), 1, 2, 3, at)
	if s.KeyID != "k2" || !s.At.Equal(at.Truncate(time.Millisecond)) {
		t.Fatalf("stamp %+v", s)
	}
	if !k.VerifyStamp(s, 1, 2, 3) || !Opens(s, fk, "hello") {
		t.Fatal("the franked message does not verify")
	}
	if k.VerifyStamp(s, 1, 2, 4) || k.VerifyStamp(s, 9, 2, 3) || k.VerifyStamp(s, 1, 9, 3) {
		t.Fatal("the tag verifies for another message")
	}
	if Opens(s, fk, "hello!") || Opens(s, []byte(strings.Repeat("g", FrankingKeyLen)), "hello") {
		t.Fatal("another text or franking key opens the commitment")
	}
	moved := s
	moved.At = s.At.Add(time.Millisecond)
	if k.VerifyStamp(moved, 1, 2, 3) {
		t.Fatal("the tag verifies at another time")
	}
	rotated, err := Parse("k3:"+base64.StdEncoding.EncodeToString([]byte(strings.Repeat("n", 32))), []string{"k2:" + secret})
	if err != nil {
		t.Fatal(err)
	}
	if !rotated.VerifyStamp(s, 1, 2, 3) {
		t.Fatal("an old key no longer verifies after rotation")
	}
	var none *Keys
	if none.VerifyStamp(s, 1, 2, 3) {
		t.Fatal("no keys verified a stamp")
	}
}

func TestParseRejectsBadKeys(t *testing.T) {
	short := base64.StdEncoding.EncodeToString([]byte("short"))
	good := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))
	for _, spec := range []string{good, "id:" + short, "id:not base64!", "bad id:" + good} {
		if _, err := Parse(spec, nil); err == nil {
			t.Errorf("accepted %q", spec)
		}
	}
	if _, err := Parse("a:"+good, []string{"a:" + good}); err == nil {
		t.Error("accepted a repeated key id")
	}
	if k, err := Parse("", nil); k != nil || err != nil {
		t.Errorf("empty: %v %v", k, err)
	}
}

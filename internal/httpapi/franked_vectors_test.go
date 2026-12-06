package httpapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/myronsi/messenger-back/internal/e2ee"
)

func TestFrankedContentMatchesTheWebAppsCanonicalJSON(t *testing.T) {
	raw, err := os.ReadFile("testdata/franked_content_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name      string `json:"name"`
		Wire      string `json:"wire"`
		Canonical string `json:"canonical"`
		HMAC      string `json:"hmac"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) < 7 {
		t.Fatalf("only %d vectors", len(vectors))
	}
	key := bytes.Repeat([]byte{7}, 32)
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			body := `[{"message_id":"1","franking_key":"` + base64.RawStdEncoding.EncodeToString(key) + `","content":` + v.Wire + `}]`
			var list []FrankedMessage
			if err := json.Unmarshal([]byte(body), &list); err != nil {
				t.Fatal(err)
			}
			franked, ok := frankedFrom(httptest.NewRecorder(), &list)
			if !ok {
				t.Fatal("refused")
			}
			canonical, err := e2ee.Canonical(franked[0].Content)
			if err != nil {
				t.Fatal(err)
			}
			if string(canonical) != v.Canonical {
				t.Fatalf("canonical JSON differs\n go: %s\n js: %s", canonical, v.Canonical)
			}
			mac := hmac.New(sha256.New, key)
			mac.Write(canonical)
			if got := hex.EncodeToString(mac.Sum(nil)); got != v.HMAC {
				t.Fatalf("hmac %s, web app %s", got, v.HMAC)
			}
		})
	}
}

package httpapi

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func gzipped(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestToDeviceAcceptsGzipBodiesWithinTheLimit(t *testing.T) {
	e := newE2EEEnv(t)
	home := e.register(t, "gzip_e2ee")
	e.device(t, home.access)
	other := e.loginSession(t, "gzip_e2ee")
	e.device(t, other.access)
	user := e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: home.access}).json()["user_id"].(string)
	body := func(content map[string]any) []byte {
		raw, err := json.Marshal(map[string]any{"messages": map[string]any{user: map[string]any{"*": content}}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	send := func(txn, encoding string, raw []byte) reply {
		return e.do(t, request{method: http.MethodPut, path: "/e2ee/to-device/m.room.encrypted/" + txn, token: home.access,
			body: string(raw), header: map[string]string{"Content-Encoding": encoding}})
	}

	if r := send("gz1", "gzip", gzipped(t, body(map[string]any{"n": 1}))); r.Code != http.StatusOK {
		t.Fatalf("gzip body: %d %s", r.Code, r.Body)
	}
	if r := send("gz2", "", body(map[string]any{"n": 2})); r.Code != http.StatusOK {
		t.Fatalf("plain body: %d %s", r.Code, r.Body)
	}
	got := e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: other.access}).json()
	if events, _ := got["to_device"].(map[string]any)["events"].([]any); len(events) != 2 {
		t.Fatalf("delivered: %v", got["to_device"])
	}

	bomb := gzipped(t, body(map[string]any{"pad": strings.Repeat("A", 8<<20)}))
	if len(bomb) >= 1<<16 {
		t.Fatalf("the compressed bomb is %d bytes, not under the body limit", len(bomb))
	}
	if r := send("gz3", "gzip", bomb); r.Code != http.StatusRequestEntityTooLarge || r.code() != string(ErrorCodePayloadTooLarge) {
		t.Fatalf("inflated over the limit: %d %s", r.Code, r.Body)
	}
	if r := send("gz4", "br", body(map[string]any{"n": 4})); r.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("brotli: %d %s", r.Code, r.Body)
	}
	if r := send("gz5", "gzip", []byte("not gzip")); r.Code != http.StatusBadRequest {
		t.Fatalf("broken gzip: %d %s", r.Code, r.Body)
	}
	cut := gzipped(t, body(map[string]any{"n": 6}))
	if r := send("gz6", "gzip", cut[:len(cut)-6]); r.Code != http.StatusBadRequest {
		t.Fatalf("truncated gzip: %d %s", r.Code, r.Body)
	}
}

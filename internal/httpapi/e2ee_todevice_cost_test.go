package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func mxidUser(t *testing.T, mxid string) int64 {
	t.Helper()
	local, _, _ := strings.Cut(strings.TrimPrefix(mxid, "@"), ":")
	id, err := strconv.ParseInt(local, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func olmShareBody(t *testing.T, devices map[int64][]uuid.UUID) []byte {
	t.Helper()
	random := func(n int) string {
		b := make([]byte, n)
		_, _ = rand.Read(b)
		return base64.RawStdEncoding.EncodeToString(b)
	}
	messages := map[string]any{}
	for uid, sessions := range devices {
		byDevice := map[string]any{}
		for _, s := range sessions {
			byDevice[s.String()] = map[string]any{
				"algorithm":  "m.olm.v1.curve25519-aes-sha2",
				"sender_key": random(32),
				"ciphertext": map[string]any{random(32): map[string]any{"type": 0, "body": random(1650)}},
			}
		}
		messages["@"+strconv.FormatInt(uid, 10)+":messenger"] = byDevice
	}
	raw, err := json.Marshal(map[string]any{"messages": messages})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	t.Logf("share body: %d bytes, %d gzipped", len(raw), out.Len())
	return out.Bytes()
}

func TestToDeviceShareCost(t *testing.T) {
	e := newE2EEEnvSized(t, false, 1<<20)
	ctx := context.Background()
	sharer := e.register(t, "cost_sharer")
	e.device(t, sharer.access)
	sharerID := mxidUser(t, e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: sharer.access}).json()["user_id"].(string))

	devices := map[int64][]uuid.UUID{}
	for i := range 125 {
		u, err := e.store.Users().Register(ctx, fmt.Sprintf("cost_member%d", i), "member", "hash")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.store.Chats().CreateDirect(ctx, sharerID, u.ID); err != nil {
			t.Fatal(err)
		}
		rows, err := e.store.Pool().Query(ctx, `INSERT INTO user_sessions (user_id, refresh_token_hash, expires_at)
			SELECT $1, 'cost-' || gen_random_uuid(), now() + interval '1 hour' FROM generate_series(1, 2) RETURNING id`, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.Pool().Exec(ctx, `INSERT INTO e2ee_devices (session_id, user_id, device_keys)
			SELECT id, $2, jsonb_build_object('device_id', id) FROM unnest($1::uuid[]) id`, ids, u.ID); err != nil {
			t.Fatal(err)
		}
		devices[u.ID] = ids
	}
	body := string(olmShareBody(t, devices))
	send := func(txn string) {
		t.Helper()
		r := e.do(t, request{method: http.MethodPut, path: "/e2ee/to-device/m.room.encrypted/" + txn, token: sharer.access,
			body: body, header: map[string]string{"Content-Encoding": "gzip"}})
		if r.Code != http.StatusOK {
			t.Fatalf("share %s: %d %s", txn, r.Code, r.Body)
		}
	}
	for i := range 5 {
		send(fmt.Sprintf("warm%d", i))
	}
	const n = 100
	pgBefore := postgresCPU(t, e)
	started := time.Now()
	for i := range n {
		send(fmt.Sprintf("share%d", i))
	}
	elapsed := time.Since(started)
	t.Logf("250 devices of 125 users: %v per share, one at a time", elapsed/n)
	if pgBefore >= 0 {
		t.Logf("postgres backend CPU: %v per share", (postgresCPU(t, e)-pgBefore)/n)
	}
	var queued int
	_ = e.store.Pool().QueryRow(ctx, `SELECT count(*) FROM e2ee_to_device`).Scan(&queued)
	if queued != (n+5)*250 {
		t.Fatalf("%d entries queued, want %d", queued, (n+5)*250)
	}
}

func postgresCPU(t *testing.T, e *e2eeEnv) time.Duration {
	t.Helper()
	rows, err := e.store.Pool().Query(context.Background(),
		`SELECT pg_read_file('/proc/' || pid || '/stat') FROM pg_stat_activity WHERE datname = current_database()`)
	if err != nil {
		return -1
	}
	stats, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return -1
	}
	var ticks int64
	for _, st := range stats {
		fields := strings.Fields(st[strings.LastIndexByte(st, ')')+1:])
		if len(fields) < 13 {
			return -1
		}
		user, _ := strconv.ParseInt(fields[11], 10, 64)
		system, _ := strconv.ParseInt(fields[12], 10, 64)
		ticks += user + system
	}
	return time.Duration(ticks) * 10 * time.Millisecond
}

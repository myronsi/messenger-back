package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func bulkE2EEDevices(t *testing.T, s *Store, userID int64, n int) []uuid.UUID {
	t.Helper()
	ctx := context.Background()
	rows, err := s.Pool().Query(ctx, `INSERT INTO user_sessions (user_id, refresh_token_hash, expires_at)
		SELECT $1, 'bulk-' || gen_random_uuid(), now() + interval '1 hour' FROM generate_series(1, $2::int) RETURNING id`, userID, n)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `INSERT INTO e2ee_devices (session_id, user_id, device_keys)
		SELECT id, $2, jsonb_build_object('device_id', id) FROM unnest($1::uuid[]) id`, ids, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `INSERT INTO e2ee_fallback_keys (session_id, algorithm, key_id, key_json)
		SELECT id, 'signed_curve25519', 'fallback1', jsonb_build_object('key', id) FROM unnest($1::uuid[]) id`, ids); err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestE2EEClaimKeysForManyDevicesWithoutOneTimeKeys(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	crowd := mustUser(t, s, "crowd")
	devices := bulkE2EEDevices(t, s, crowd.ID, 1500)
	anna := mustUser(t, s, "anna")
	fresh := e2eeDevice(t, s, anna.ID, 2)

	claims := make([]E2EEKeyClaim, 0, len(devices)+2)
	for _, d := range devices {
		claims = append(claims, E2EEKeyClaim{UserID: crowd.ID, SessionID: d, Algorithm: "signed_curve25519"})
	}
	claims = append(claims,
		E2EEKeyClaim{UserID: anna.ID, SessionID: fresh, Algorithm: "signed_curve25519"},
		E2EEKeyClaim{UserID: anna.ID, SessionID: fresh, Algorithm: "signed_curve25519"},
		E2EEKeyClaim{UserID: anna.ID, SessionID: uuid.New(), Algorithm: "signed_curve25519"},
	)
	started := time.Now()
	got, err := s.E2EE().ClaimKeys(ctx, claims)
	took := time.Since(started)
	t.Logf("claimed %d devices in %v", len(claims), took)
	if err != nil {
		t.Fatal(err)
	}
	if took > 2*time.Second {
		t.Fatalf("claiming 1,501 devices took %v", took)
	}
	if len(got) != len(devices)+1 {
		t.Fatalf("claimed %d keys, want %d", len(got), len(devices)+1)
	}
	for i, d := range devices {
		if got[i].SessionID != d || got[i].UserID != crowd.ID || got[i].KeyID != "fallback1" {
			t.Fatalf("claim %d = %+v, want the fallback key of %s", i, got[i], d)
		}
	}
	if last := got[len(got)-1]; last.SessionID != fresh || last.UserID != anna.ID || last.KeyID != "key0" {
		t.Fatalf("device with one-time keys got %+v", last)
	}
	var unused int
	if err := s.Pool().QueryRow(ctx, `SELECT count(*) FROM e2ee_fallback_keys WHERE session_id = ANY($1) AND NOT used`, devices).Scan(&unused); err != nil || unused != 0 {
		t.Fatalf("unused fallback keys after the claim: %d, %v", unused, err)
	}
	var left int
	if err := s.Pool().QueryRow(ctx, `SELECT count(*) FROM e2ee_one_time_keys WHERE session_id = $1`, fresh).Scan(&left); err != nil || left != 1 {
		t.Fatalf("one-time keys left on the fresh device: %d, %v", left, err)
	}
}

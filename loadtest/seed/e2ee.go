package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const (
	e2eePrefix       = "e2eload_"
	encryptedGroup   = "E2EE load group"
	switchGroup      = "E2EE load switch group"
	heavyDevices     = 20
	deviceLifetime   = 30 * 24 * time.Hour
	backupAlgorithm  = "m.megolm_backup.v1.curve25519-aes-sha2"
	maxOneTimeKeys   = 99
	seedUserAgent    = "loadtest-seed"
	seedPasswordHash = "!"
	allMembersFormat = e2eePrefix + "m%04d"
	maxSeedMembers   = 1000
)

type e2eeOptions struct {
	members, senders, heavy, otks, unready int
	secret                                 string
}

func (o e2eeOptions) validate() error {
	switch {
	case o.members < 2 || o.members > maxSeedMembers:
		return fmt.Errorf("-e2ee-group must be between 2 and %d", maxSeedMembers)
	case o.senders < 1 || o.senders >= o.members || o.senders > 255:
		return errors.New("-senders must be at least 1, at most 255 and fewer than the members")
	case o.heavy < 0 || o.heavy > 100:
		return errors.New("-heavy is a percentage between 0 and 100")
	case o.otks < 0 || o.otks > maxOneTimeKeys:
		return fmt.Errorf("-otks must be between 0 and %d", maxOneTimeKeys)
	case o.unready < 0 || o.unready > o.members-o.senders:
		return errors.New("-unready must be between 0 and the silent members")
	}
	return nil
}

func (o e2eeOptions) silent() int { return o.members - o.senders }

func (o e2eeOptions) heavyMembers() int { return (o.silent()*o.heavy + 99) / 100 }

func (o e2eeOptions) devicesOf(i int) int {
	if i < o.heavyMembers() {
		return heavyDevices
	}
	return 1 + i%2
}

type Member struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

type e2eeSeed struct {
	EncryptedGroupID string   `json:"encrypted_group_id"`
	SwitchGroupID    string   `json:"switch_group_id,omitempty"`
	Senders          []Member `json:"senders"`
	Members          int      `json:"members"`
	SeededDevices    int      `json:"seeded_devices"`
	HeavyMembers     int      `json:"heavy_members"`
	Unready          int      `json:"unready"`
}

type registerFunc func(ctx context.Context, i int, username, displayName string) (int64, error)

type seeder struct {
	pg       *postgres.Store
	keys     *e2ee.Service
	server   string
	opts     e2eeOptions
	register registerFunc
}

func (s *seeder) mxid(userID int64) string {
	return "@" + strconv.FormatInt(userID, 10) + ":" + s.server
}

func (s *seeder) seed(ctx context.Context) (e2eeSeed, error) {
	if err := s.opts.validate(); err != nil {
		return e2eeSeed{}, err
	}
	out := e2eeSeed{Members: s.opts.members, HeavyMembers: s.opts.heavyMembers(), Unready: s.opts.unready}
	senders := make([]int64, s.opts.senders)
	for i := range senders {
		name := fmt.Sprintf(e2eePrefix+"s%03d", i)
		id, err := s.register(ctx, i, name, "E2EE load sender "+strconv.Itoa(i+1))
		if err != nil {
			return e2eeSeed{}, fmt.Errorf("sender %s: %w", name, err)
		}
		senders[i] = id
		out.Senders = append(out.Senders, Member{ID: strconv.FormatInt(id, 10), Username: name})
	}
	silent, devices, err := s.silentMembers(ctx)
	if err != nil {
		return e2eeSeed{}, err
	}
	out.SeededDevices = devices
	gid, err := s.group(ctx, senders[0], encryptedGroup, true, append(senders[1:len(senders):len(senders)], silent...))
	if err != nil {
		return e2eeSeed{}, fmt.Errorf("encrypted group: %w", err)
	}
	out.EncryptedGroupID = strconv.FormatInt(gid, 10)
	if s.opts.unready == 0 {
		return out, nil
	}
	unready := make([]int64, s.opts.unready)
	for i := range unready {
		name := fmt.Sprintf(e2eePrefix+"u%04d", i)
		if unready[i], err = s.silentUser(ctx, name, "E2EE load unready "+strconv.Itoa(i+1)); err != nil {
			return e2eeSeed{}, err
		}
	}
	members := append(append(senders[1:len(senders):len(senders)], silent[:len(silent)-s.opts.unready]...), unready...)
	sid, err := s.group(ctx, senders[0], switchGroup, false, members)
	if err != nil {
		return e2eeSeed{}, fmt.Errorf("switch group: %w", err)
	}
	out.SwitchGroupID = strconv.FormatInt(sid, 10)
	return out, nil
}

func (s *seeder) silentMembers(ctx context.Context) ([]int64, int, error) {
	n := s.opts.silent()
	ids := make([]int64, n)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		devices  int
	)
	slots := make(chan struct{}, seedWorkers)
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			id, added, err := s.member(ctx, i)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				firstErr = err
				return
			}
			ids[i] = id
			devices += added
		})
	}
	wg.Wait()
	return ids, devices, firstErr
}

func (s *seeder) silentUser(ctx context.Context, username, displayName string) (int64, error) {
	u, err := s.pg.Users().GetByUsername(ctx, username)
	if err == nil {
		var seeded bool
		if err := s.pg.Pool().QueryRow(ctx, `SELECT password_hash = $2 FROM users WHERE id = $1`, u.ID, seedPasswordHash).Scan(&seeded); err != nil {
			return 0, fmt.Errorf("user %s: %w", username, err)
		}
		if !seeded {
			return 0, fmt.Errorf("user %s exists and was not created by the seed; pick another prefix or remove that account first", username)
		}
		return u.ID, nil
	}
	if !errors.Is(err, postgres.ErrNotFound) {
		return 0, fmt.Errorf("user %s: %w", username, err)
	}
	u, err = s.pg.Users().Create(ctx, username, displayName, seedPasswordHash)
	if err != nil {
		return 0, fmt.Errorf("user %s: %w", username, err)
	}
	return u.ID, nil
}

func (s *seeder) member(ctx context.Context, i int) (int64, int, error) {
	name := fmt.Sprintf(allMembersFormat, i)
	uid, err := s.silentUser(ctx, name, "E2EE load member "+strconv.Itoa(i+1))
	if err != nil {
		return 0, 0, err
	}
	var have int
	if err := s.pg.Pool().QueryRow(ctx, `SELECT count(*) FROM e2ee_devices WHERE user_id = $1`, uid).Scan(&have); err != nil {
		return 0, 0, fmt.Errorf("devices of %s: %w", name, err)
	}
	mxid := s.mxid(uid)
	var added []device
	var principal e2ee.Principal
	for range s.opts.devicesOf(i) - have {
		d, p, err := s.device(ctx, uid, mxid)
		if err != nil {
			return 0, 0, fmt.Errorf("device of %s: %w", name, err)
		}
		added, principal = append(added, d), p
	}
	if len(added) == 0 {
		return uid, 0, nil
	}
	id, err := newIdentity(s.opts.secret, name, mxid)
	if err != nil {
		return 0, 0, err
	}
	if err := s.crossSign(ctx, principal, id, added); err != nil {
		return 0, 0, fmt.Errorf("cross-signing of %s: %w", name, err)
	}
	return uid, len(added), nil
}

func randomHex() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (s *seeder) device(ctx context.Context, uid int64, mxid string) (device, e2ee.Principal, error) {
	hash, err := randomHex()
	if err != nil {
		return device{}, e2ee.Principal{}, err
	}
	agent := seedUserAgent
	sess, err := s.pg.Sessions().Create(ctx, postgres.NewSession{
		UserID: uid, RefreshTokenHash: hash, UserAgent: &agent, ExpiresAt: time.Now().Add(deviceLifetime),
	})
	if err != nil {
		return device{}, e2ee.Principal{}, err
	}
	p := e2ee.Principal{UserID: uid, SessionID: sess.ID}
	d, err := newDevice(mxid, sess.ID.String())
	if err != nil {
		return device{}, e2ee.Principal{}, err
	}
	raw, err := json.Marshal(d.obj)
	if err != nil {
		return device{}, e2ee.Principal{}, err
	}
	otks, err := d.curveKeys(mxid, uint32(s.opts.otks), false) //nolint:gosec // validated to 0-99
	if err != nil {
		return device{}, e2ee.Principal{}, err
	}
	fallback, err := d.curveKeys(mxid, 1, true)
	if err != nil {
		return device{}, e2ee.Principal{}, err
	}
	if _, err := s.keys.Upload(ctx, p, e2ee.UploadRequest{DeviceKeys: raw, OneTimeKeys: otks, FallbackKeys: fallback}); err != nil {
		return device{}, e2ee.Principal{}, err
	}
	return d, p, nil
}

func (s *seeder) crossSign(ctx context.Context, p e2ee.Principal, id identity, devices []device) error {
	master, err := id.crossKey("master", id.master)
	if err != nil {
		return err
	}
	self, err := id.crossKey("self_signing", id.selfSigning)
	if err != nil {
		return err
	}
	usr, err := id.crossKey("user_signing", id.userSigning)
	if err != nil {
		return err
	}
	if err := s.keys.UploadSigningKeys(ctx, p, e2ee.SigningKeysRequest{MasterKey: master, SelfSigningKey: self, UserSigningKey: usr}); err != nil {
		return err
	}
	sigs := make(map[string]json.RawMessage, len(devices))
	for _, d := range devices {
		raw, err := signed(d.obj, id.mxid, "ed25519:"+publicOf(id.selfSigning), id.selfSigning)
		if err != nil {
			return err
		}
		sigs[d.id] = raw
	}
	res, err := s.keys.UploadSignatures(ctx, p, map[string]map[string]json.RawMessage{id.mxid: sigs})
	if err != nil {
		return err
	}
	if len(res.Failures) > 0 {
		return fmt.Errorf("device signatures refused: %v", res.Failures)
	}
	_, err = s.keys.CurrentBackup(ctx, p)
	if err == nil {
		return nil
	}
	if !errors.Is(err, e2ee.ErrNotFound) {
		return err
	}
	auth, err := id.backupAuthData()
	if err != nil {
		return err
	}
	_, err = s.keys.CreateBackup(ctx, p, e2ee.BackupVersionRequest{Algorithm: backupAlgorithm, AuthData: auth})
	return err
}

func (s *seeder) group(ctx context.Context, owner int64, name string, encrypted bool, members []int64) (int64, error) {
	var id int64
	err := s.pg.Pool().QueryRow(ctx, `SELECT id FROM chats WHERE type = 'group' AND created_by = $1 AND name = $2 ORDER BY id LIMIT 1`,
		owner, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		g, err := s.pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: name, Encrypted: encrypted, MemberIDs: members})
		return g.ID, err
	}
	if err != nil {
		return 0, err
	}
	_, err = s.pg.Pool().Exec(ctx, `INSERT INTO participants (chat_id, user_id) SELECT $1, unnest($2::bigint[]) ON CONFLICT DO NOTHING`, id, members)
	return id, err
}

type deleteFunc func(ctx context.Context, userID int64) (postgres.DeletedAccount, error)

func deleteSeeded(ctx context.Context, pg *postgres.Store, remove deleteFunc) (int, error) {
	rows, err := pg.Pool().Query(ctx, `SELECT id FROM users WHERE username LIKE 'e2eload\_%' AND password_hash = $1 ORDER BY id`, seedPasswordHash)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return 0, err
	}
	for n, id := range ids {
		if _, err := remove(ctx, id); err != nil && !errors.Is(err, postgres.ErrNotFound) {
			return n, fmt.Errorf("delete user %d: %w", id, err)
		}
	}
	return len(ids), nil
}

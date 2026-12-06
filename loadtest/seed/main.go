// Command seed prepares users for the load tests: it registers (or logs in) load_00000…, pairs them into direct
// chats and writes their access tokens and chats as JSON for the k6 scripts. It runs with the API's
// environment (DATABASE_URL, REDIS_URL, JWT_SECRET, …) against a test environment, never production: it refuses
// to run unless APP_ENV is test, or -allow-env names the environment (staging runs with APP_ENV=production).
// The users' password comes from LOADTEST_PASSWORD, so nobody else knows it.
//
//	LOADTEST_PASSWORD=… go run ./loadtest/seed -users 1000 -out loadtest/users.json
//
// With -channel N the users instead subscribe to one new channel of N subscribers: load_00000 owns and posts,
// the other users listen, and the remaining subscribers are accounts without tokens that never connect.
//
//	LOADTEST_PASSWORD=… go run ./loadtest/seed -users 1000 -channel 10000 -out loadtest/users.json
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/auth"
	"github.com/myronsi/messenger-back/internal/config"
	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
)

// User is one line of the output.
type User struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	AccessToken string `json:"access_token"`
	// ChatID is the direct chat with the neighbour (users 2k and 2k+1 share one).
	ChatID string `json:"chat_id"`
	PeerID string `json:"peer_id"`
}

func main() {
	n := flag.Int("users", 100, "how many users (even: they share chats in pairs)")
	out := flag.String("out", "loadtest/users.json", "where to write the users")
	allow := flag.String("allow-env", "", "seed although APP_ENV is this (not test), e.g. on staging")
	channel := flag.Int("channel", 0, "subscribers of one new channel instead of direct chats (at least -users)")
	group := flag.Int("e2ee-group", 0, "members of one encrypted group with seeded keys instead of direct chats")
	senders := flag.Int("senders", 10, "with -e2ee-group: members who log in with LOADTEST_PASSWORD and set up keys themselves")
	heavy := flag.Int("heavy", 0, "with -e2ee-group: percent of the silent members with 20 devices")
	otks := flag.Int("otks", 50, "with -e2ee-group: one-time keys per seeded device")
	unready := flag.Int("unready", 0, "with -e2ee-group: also a plain group of the same size in which this many members have no keys")
	report := flag.Bool("report", false, "print the preview, peer-query and inbox checks for the encrypted group in -out")
	remove := flag.Bool("delete", false, "delete every account the encrypted-group seed made")
	flag.Parse()
	var err error
	switch {
	case *report:
		err = runReport(*out, *allow)
	case *remove:
		err = runDelete(*allow)
	case *group > 0:
		err = runE2EE(e2eeOptions{members: *group, senders: *senders, heavy: *heavy, otks: *otks, unready: *unready}, *out, *allow)
	default:
		err = run(*n, *channel, *out, *allow)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

type deps struct {
	cfg  config.Config
	pg   *postgres.Store
	auth *auth.Service
}

func connect(ctx context.Context, allowEnv string) (*deps, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	if cfg.Env != "test" && (allowEnv == "" || allowEnv != cfg.Env) {
		return nil, nil, fmt.Errorf("refusing to seed with APP_ENV=%s: only test environments, or -allow-env %s for this one", cfg.Env, cfg.Env)
	}
	pg, err := postgres.New(ctx, cfg.DatabaseURL.Reveal(), postgres.Options{MaxConns: seedWorkers})
	if err != nil {
		return nil, nil, err
	}
	rd, err := redis.New(cfg.RedisURL.Reveal(), redis.Options{Timeout: cfg.Redis.Timeout})
	if err != nil {
		pg.Close()
		return nil, nil, err
	}
	closeAll := func() {
		_ = rd.Close()
		pg.Close()
	}
	key, err := base64.StdEncoding.DecodeString(cfg.EncryptionKey.Reveal())
	if err != nil {
		closeAll()
		return nil, nil, fmt.Errorf("decode ENCRYPTION_KEY: %w", err)
	}
	svc, err := auth.NewService(pg, rd.Client(), auth.Config{
		JWTSecret: []byte(cfg.JWTSecret.Reveal()), EncryptionKey: key, RecoveryPepper: []byte(cfg.RecoveryPepper.Reveal()),
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		closeAll()
		return nil, nil, err
	}
	return &deps{cfg: cfg, pg: pg, auth: svc}, closeAll, nil
}

func loadtestPassword() (string, error) {
	password := os.Getenv("LOADTEST_PASSWORD")
	if len(password) < 16 {
		return "", errors.New("LOADTEST_PASSWORD must be set (16+ characters): the load test users' password")
	}
	return password, nil
}

func run(n, channel int, out, allowEnv string) error {
	ctx := context.Background()
	if channel > 0 && (n < 2 || channel < n || channel > postgres.MaxGroupMembers) {
		return fmt.Errorf("-channel must be between -users and %d", postgres.MaxGroupMembers)
	}
	if channel == 0 && (n < 2 || n%2 != 0) {
		return errors.New("-users must be even and at least 2: users share direct chats in pairs")
	}
	password, err := loadtestPassword()
	if err != nil {
		return err
	}
	d, closeAll, err := connect(ctx, allowEnv)
	if err != nil {
		return err
	}
	defer closeAll()

	users := make([]User, n)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	slots := make(chan struct{}, seedWorkers)
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			u, err := seedUser(ctx, d.auth, i, password)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				firstErr = err
				return
			}
			users[i] = u
		})
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if channel > 0 {
		if err := seedChannel(ctx, d.pg, users, channel); err != nil {
			return err
		}
	}
	for i := 0; channel == 0 && i+1 < n; i += 2 {
		a, _ := strconv.ParseInt(users[i].ID, 10, 64)
		b, _ := strconv.ParseInt(users[i+1].ID, 10, 64)
		chat, _, err := d.pg.Chats().CreateDirect(ctx, a, b)
		if err != nil {
			return fmt.Errorf("chat %d: %w", i, err)
		}
		id := strconv.FormatInt(chat.ID, 10)
		users[i].ChatID, users[i+1].ChatID = id, id
		users[i].PeerID, users[i+1].PeerID = users[i+1].ID, users[i].ID
	}
	if err := writeJSON(out, users); err != nil {
		return err
	}
	fmt.Printf("seeded %d users into %s\n", n, out)
	return nil
}

func writeJSON(out string, v any) error {
	// The file holds access tokens: readable for its owner only.
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // a path the operator chose
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(f)
	enc.SetIndent("", " ")
	return enc.Encode(v) //nolint:gosec // writing the test users' tokens is the point
}

const seedWorkers = 8

func seedUser(ctx context.Context, svc *auth.Service, i int, password string) (User, error) {
	if i < 0 || i > 0xffffff {
		return User{}, fmt.Errorf("user %d: at most %d users", i, 0xffffff)
	}
	client := auth.Client{IP: netip.AddrFrom4([4]byte{10, byte(i >> 16 & 0xff), byte(i >> 8 & 0xff), byte(i & 0xff)}), UserAgent: "loadtest-seed"}
	name := fmt.Sprintf("load_%05d", i)
	tokens, err := svc.Register(ctx, client, name, "Load "+strconv.Itoa(i), password, nil, auth.Consent{})
	if errors.Is(err, auth.ErrUsernameTaken) {
		res, lerr := svc.Login(ctx, client, name, password)
		if lerr != nil {
			return User{}, fmt.Errorf("login %s: %w", name, lerr)
		}
		tokens = res.Tokens
	} else if err != nil {
		return User{}, fmt.Errorf("register %s: %w", name, err)
	}
	return User{ID: strconv.FormatInt(tokens.User.ID, 10), Username: name, AccessToken: tokens.AccessToken}, nil
}

func seedChannel(ctx context.Context, pg *postgres.Store, users []User, subscribers int) error {
	ids := make([]int64, len(users))
	for i, u := range users {
		ids[i], _ = strconv.ParseInt(u.ID, 10, 64)
	}
	ch, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: ids[0], Name: "Load channel", Mode: postgres.ModeChannel})
	if err != nil {
		return fmt.Errorf("channel: %w", err)
	}
	if _, err := pg.Pool().Exec(ctx, `INSERT INTO participants (chat_id, user_id) SELECT $1, unnest($2::bigint[])`, ch.ID, ids[1:]); err != nil {
		return fmt.Errorf("listeners: %w", err)
	}
	silent := subscribers - len(users)
	if _, err := pg.Pool().Exec(ctx, `INSERT INTO users (username, display_name, password_hash)
		SELECT 'loadsub_' || lpad(g::text, 5, '0'), 'Silent ' || g, '!' FROM generate_series(1, $1::int) g
		ON CONFLICT DO NOTHING`, silent); err != nil {
		return fmt.Errorf("silent subscribers: %w", err)
	}
	if _, err := pg.Pool().Exec(ctx, `INSERT INTO participants (chat_id, user_id)
		SELECT $1, id FROM users WHERE username LIKE 'loadsub\_%' ORDER BY username LIMIT $2`, ch.ID, silent); err != nil {
		return fmt.Errorf("silent subscribers: %w", err)
	}
	id := strconv.FormatInt(ch.ID, 10)
	for i := range users {
		users[i].ChatID, users[i].PeerID = id, users[0].ID
	}
	fmt.Printf("channel %s: %d subscribers, %d of them with tokens\n", id, subscribers, len(users))
	return nil
}

func runE2EE(opts e2eeOptions, out, allowEnv string) error {
	ctx := context.Background()
	if err := opts.validate(); err != nil {
		return err
	}
	password, err := loadtestPassword()
	if err != nil {
		return err
	}
	opts.secret = password
	d, closeAll, err := connect(ctx, allowEnv)
	if err != nil {
		return err
	}
	defer closeAll()
	if !d.cfg.E2EE.Enabled() {
		return errors.New("E2EE_SERVER_NAME is empty: this environment has no end-to-end encryption")
	}
	keys, err := e2ee.New(e2ee.Config{ServerName: d.cfg.E2EE.ServerName}, d.pg.E2EE(), d.auth, quiet{}, slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	start := time.Now()
	s := &seeder{pg: d.pg, keys: keys, server: d.cfg.E2EE.ServerName, opts: opts, register: senderAccount(d, password)}
	seed, err := s.seed(ctx)
	if err != nil {
		return err
	}
	if err := writeJSON(out, seed); err != nil {
		return err
	}
	fmt.Printf("encrypted group %s: %d members (%d senders), %d new devices, %d members with %d devices; switch group %q with %d unready; %s; wrote %s\n",
		seed.EncryptedGroupID, seed.Members, len(seed.Senders), seed.SeededDevices, seed.HeavyMembers, heavyDevices,
		seed.SwitchGroupID, seed.Unready, time.Since(start).Round(time.Second), out)
	return nil
}

type quiet struct{}

func (quiet) E2EESessions(context.Context, map[uuid.UUID]int64) {}

func (quiet) E2EEUsers(context.Context, []int64) {}

func senderAccount(d *deps, password string) registerFunc {
	return func(ctx context.Context, i int, username, displayName string) (int64, error) {
		u, err := d.pg.Users().GetByUsername(ctx, username)
		if err == nil {
			return u.ID, nil
		}
		if !errors.Is(err, postgres.ErrNotFound) {
			return 0, err
		}
		client := auth.Client{IP: netip.AddrFrom4([4]byte{10, 250, 0, byte(i)}), UserAgent: seedUserAgent} //nolint:gosec // at most 255 senders
		tokens, err := d.auth.Register(ctx, client, username, displayName, password, nil, auth.Consent{})
		if err != nil {
			return 0, err
		}
		return tokens.User.ID, nil
	}
}

func runReport(out, allowEnv string) error {
	ctx := context.Background()
	raw, err := os.ReadFile(out) //nolint:gosec // a path the operator chose
	if err != nil {
		return err
	}
	var seed e2eeSeed
	if err := json.Unmarshal(raw, &seed); err != nil {
		return fmt.Errorf("%s: %w", out, err)
	}
	d, closeAll, err := connect(ctx, allowEnv)
	if err != nil {
		return err
	}
	defer closeAll()
	return (&reporter{w: os.Stdout, pool: d.pg.Pool(), pg: d.pg}).run(ctx, seed)
}

func runDelete(allowEnv string) error {
	ctx := context.Background()
	d, closeAll, err := connect(ctx, allowEnv)
	if err != nil {
		return err
	}
	defer closeAll()
	n, err := deleteSeeded(ctx, d.pg, d.auth.DeleteAccountByStaff)
	if err != nil {
		return err
	}
	fmt.Printf("deleted %d %s* accounts\n", n, e2eePrefix)
	return nil
}

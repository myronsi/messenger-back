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

	"github.com/myronsi/messenger-back/internal/auth"
	"github.com/myronsi/messenger-back/internal/config"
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
	flag.Parse()
	if err := run(*n, *channel, *out, *allow); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func run(n, channel int, out, allowEnv string) error {
	ctx := context.Background()
	if channel > 0 && (n < 2 || channel < n || channel > postgres.MaxGroupMembers) {
		return fmt.Errorf("-channel must be between -users and %d", postgres.MaxGroupMembers)
	}
	if channel == 0 && (n < 2 || n%2 != 0) {
		return errors.New("-users must be even and at least 2: users share direct chats in pairs")
	}
	password := os.Getenv("LOADTEST_PASSWORD")
	if len(password) < 16 {
		return errors.New("LOADTEST_PASSWORD must be set (16+ characters): the load test users' password")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.Env != "test" && (allowEnv == "" || allowEnv != cfg.Env) {
		return fmt.Errorf("refusing to seed with APP_ENV=%s: only test environments, or -allow-env %s for this one", cfg.Env, cfg.Env)
	}
	log := slog.New(slog.DiscardHandler)
	pg, err := postgres.New(ctx, cfg.DatabaseURL.Reveal(), postgres.Options{MaxConns: seedWorkers})
	if err != nil {
		return err
	}
	defer pg.Close()
	rd, err := redis.New(cfg.RedisURL.Reveal(), redis.Options{Timeout: cfg.Redis.Timeout})
	if err != nil {
		return err
	}
	defer func() { _ = rd.Close() }()
	key, err := base64.StdEncoding.DecodeString(cfg.EncryptionKey.Reveal())
	if err != nil {
		return fmt.Errorf("decode ENCRYPTION_KEY: %w", err)
	}
	svc, err := auth.NewService(pg, rd.Client(), auth.Config{
		JWTSecret: []byte(cfg.JWTSecret.Reveal()), EncryptionKey: key, RecoveryPepper: []byte(cfg.RecoveryPepper.Reveal()),
	}, log)
	if err != nil {
		return err
	}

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
			u, err := seedUser(ctx, svc, i, password)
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
		if err := seedChannel(ctx, pg, users, channel); err != nil {
			return err
		}
	}
	for i := 0; channel == 0 && i+1 < n; i += 2 {
		a, _ := strconv.ParseInt(users[i].ID, 10, 64)
		b, _ := strconv.ParseInt(users[i+1].ID, 10, 64)
		chat, _, err := pg.Chats().CreateDirect(ctx, a, b)
		if err != nil {
			return fmt.Errorf("chat %d: %w", i, err)
		}
		id := strconv.FormatInt(chat.ID, 10)
		users[i].ChatID, users[i+1].ChatID = id, id
		users[i].PeerID, users[i+1].PeerID = users[i+1].ID, users[i].ID
	}
	// The file holds access tokens: readable for its owner only.
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // a path the operator chose
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(f)
	enc.SetIndent("", " ")
	if err := enc.Encode(users); err != nil { //nolint:gosec // writing the test users' tokens is the point
		return err
	}
	fmt.Printf("seeded %d users into %s\n", n, out)
	return nil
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

// Package testenv gives integration tests of several packages real stores: a fresh PostgreSQL database with
// the schema, a Redis key namespace and a ScyllaDB keyspace with the migrations applied. Each skips the
// test when its TEST_* variable is not set. Only tests import this package.
package testenv

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gocql/gocql"
	"github.com/jackc/pgx/v5"

	"github.com/myronsi/messenger-back/internal/store/elastic"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

// root is the repository root, found from this file's location.
func root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func randomName(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Postgres returns a store on a new database with every migration applied; the database is dropped when the
// test ends. It needs TEST_DATABASE_URL (a server where databases may be created).
func Postgres(t testing.TB) *postgres.Store {
	t.Helper()
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	template, err := postgresTemplate(ctx, admin)
	if err != nil {
		t.Fatalf("postgres template: %v", err)
	}
	name := randomName("test_")
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+template); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = conn.Exec(c, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = conn.Close(c)
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name

	db, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	// Each test has a database of its own, but the ScyllaDB keyspace and the search index are shared: chat ids
	// start at random, so tests do not read each other's messages.
	var start [5]byte
	_, _ = rand.Read(start[:])
	n := int64(start[0])<<32 | int64(start[1])<<24 | int64(start[2])<<16 | int64(start[3])<<8 | int64(start[4])
	if _, err := db.Exec(ctx, fmt.Sprintf("ALTER TABLE chats ALTER COLUMN id RESTART WITH %d", 1+n)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close(ctx)

	s, err := postgres.New(t.Context(), u.String(), postgres.Options{MaxConns: 8, QueryTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

const templateLockKey = 7_342_118_905

var (
	templateOnce sync.Once
	templateName string
	templateErr  error
)

func postgresTemplate(ctx context.Context, admin string) (string, error) {
	templateOnce.Do(func() { templateName, templateErr = buildPostgresTemplate(ctx, admin) })
	return templateName, templateErr
}

func buildPostgresTemplate(ctx context.Context, admin string) (string, error) {
	files, err := filepath.Glob(filepath.Join(root(), "migrations", "postgres", "*.up.sql"))
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", fmt.Errorf("no postgres migrations found")
	}
	slices.Sort(files)
	sum := sha256.New()
	migrations := make([]string, 0, len(files))
	for _, f := range files {
		sql, err := os.ReadFile(f) //nolint:gosec // the repository's own migrations
		if err != nil {
			return "", err
		}
		sum.Write([]byte(filepath.Base(f)))
		sum.Write(sql)
		migrations = append(migrations, string(sql))
	}
	name := "template_" + hex.EncodeToString(sum.Sum(nil))[:16]

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", templateLockKey); err != nil {
		return "", err
	}
	defer func() { _, _ = conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", templateLockKey) }()

	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return "", err
	}
	if exists {
		return name, nil
	}

	building := randomName("template_build_")
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+building); err != nil {
		return "", err
	}
	if err := migrate(ctx, admin, building, files, migrations); err != nil {
		_, _ = conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+building+" WITH (FORCE)")
		return "", err
	}
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+building+" RENAME TO "+name); err != nil {
		_, _ = conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+building+" WITH (FORCE)")
		return "", err
	}
	return name, nil
}

func migrate(ctx context.Context, admin, database string, files, migrations []string) error {
	u, err := url.Parse(admin)
	if err != nil {
		return err
	}
	u.Path = "/" + database
	db, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close(context.Background()) }()
	for i, sql := range migrations {
		if _, err := db.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(files[i]), err)
		}
	}
	return nil
}

// Elastic returns a store and an index alias of the test's own; the alias's indices and template are deleted
// afterwards. It needs TEST_ELASTIC_URL.
func Elastic(t testing.TB) (*elastic.Store, string) {
	t.Helper()
	u := os.Getenv("TEST_ELASTIC_URL")
	if u == "" {
		t.Skip("TEST_ELASTIC_URL is not set")
	}
	s, err := elastic.New(u)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("elasticsearch: %v", err)
	}
	alias := randomName("t")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// By name: Elasticsearch refuses wildcard deletes.
		var rows []struct {
			Index string `json:"index"`
		}
		if s.Do(ctx, "GET", "/_cat/indices/"+alias+"-v*?format=json&h=index", nil, &rows) == nil {
			for _, r := range rows {
				_ = s.Do(ctx, "DELETE", "/"+r.Index, nil, nil)
			}
		}
		_ = s.Do(ctx, "DELETE", "/_index_template/"+alias, nil, nil)
		s.Close()
	})
	return s, alias
}

// Redis returns a client and a key prefix of the test's own. It needs TEST_REDIS_URL.
func Redis(t testing.TB) (*redis.Store, string) {
	t.Helper()
	u := os.Getenv("TEST_REDIS_URL")
	if u == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	s, err := redis.New(u, redis.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("redis: %v", err)
	}
	return s, randomName("t") + ":"
}

var (
	scyllaOnce sync.Once
	keyspace   string
	scyllaErr  error
)

// Scylla returns a store on a keyspace with the migrations applied. The keyspace is shared by the tests of a
// package run (schema changes are slow), so tests must use ids of their own. It needs TEST_SCYLLA_HOSTS.
// Drop it with DropKeyspace from TestMain.
func Scylla(t testing.TB) *scylla.Store {
	t.Helper()
	hosts := scyllaHosts()
	if hosts == nil {
		t.Skip("TEST_SCYLLA_HOSTS is not set")
	}
	scyllaOnce.Do(func() { keyspace, scyllaErr = createKeyspace(hosts) })
	if scyllaErr != nil {
		t.Fatalf("scylla: %v", scyllaErr)
	}
	s := scylla.New(hosts, keyspace, scylla.Options{RequestTimeout: 10 * time.Second})
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func scyllaHosts() []string {
	v := os.Getenv("TEST_SCYLLA_HOSTS")
	if v == "" {
		return nil
	}
	return strings.Split(v, ",")
}

func createKeyspace(hosts []string) (string, error) {
	cluster := gocql.NewCluster(hosts...)
	cluster.Timeout = 30 * time.Second
	cluster.ConnectTimeout = 10 * time.Second
	sess, err := cluster.CreateSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	ks := randomName("test_")
	if err := sess.Query(`CREATE KEYSPACE ` + ks + ` WITH replication = {'class': 'NetworkTopologyStrategy', 'replication_factor': 1}`).Exec(); err != nil {
		return "", err
	}
	cluster.Keyspace = ks
	ksSess, err := cluster.CreateSession()
	if err != nil {
		return "", err
	}
	defer ksSess.Close()
	files, _ := filepath.Glob(filepath.Join(root(), "migrations", "scylla", "*.up.cql"))
	slices.Sort(files)
	if len(files) == 0 {
		return "", fmt.Errorf("no scylla migrations found")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f) //nolint:gosec // the repository's own migrations
		if err != nil {
			return "", err
		}
		for _, stmt := range strings.Split(string(raw), ";") {
			if strings.TrimSpace(stripComments(stmt)) == "" {
				continue
			}
			if err := ksSess.Query(stmt).Exec(); err != nil {
				return "", fmt.Errorf("%s: %w", filepath.Base(f), err)
			}
		}
	}
	if err := scylla.CreatePaxosTables(ksSess); err != nil {
		return "", err
	}
	return ks, nil
}

func stripComments(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// DropKeyspace drops the keyspace Scylla created, if any. Call it from TestMain after m.Run.
func DropKeyspace() {
	hosts := scyllaHosts()
	if keyspace == "" || hosts == nil {
		return
	}
	cluster := gocql.NewCluster(hosts...)
	cluster.Timeout = 30 * time.Second
	if sess, err := cluster.CreateSession(); err == nil {
		_ = sess.Query(`DROP KEYSPACE IF EXISTS ` + keyspace).Exec()
		sess.Close()
	}
}

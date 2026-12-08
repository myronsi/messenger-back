package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

const (
	reportRuns   = 5
	inboxEntries = 10_000
	inboxBytes   = 64 << 20
)

var errCaptured = errors.New("captured")

type capture struct {
	sql  string
	args []any
}

func (c *capture) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.sql, c.args = sql, args
	return pgconn.CommandTag{}, errCaptured
}

func (c *capture) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.sql, c.args = sql, args
	return nil, errCaptured
}

func (c *capture) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	c.sql, c.args = sql, args
	return capturedRow{}
}

type capturedRow struct{}

func (capturedRow) Scan(...any) error { return errCaptured }

type reporter struct {
	w    io.Writer
	pool *pgxpool.Pool
	pg   *postgres.Store
	db   sqlcdb.DBTX
}

func timed(runs int, call func() error) ([]time.Duration, error) {
	out := make([]time.Duration, 0, runs)
	for range runs {
		start := time.Now()
		if err := call(); err != nil {
			return nil, err
		}
		out = append(out, time.Since(start))
	}
	slices.Sort(out)
	return out, nil
}

func ms(d time.Duration) string {
	return strconv.FormatFloat(float64(d.Microseconds())/1000, 'f', 1, 64)
}

func spread(d []time.Duration) string {
	return fmt.Sprintf("min %s ms, median %s ms, max %s ms over %d runs", ms(d[0]), ms(d[len(d)/2]), ms(d[len(d)-1]), len(d))
}

func (r *reporter) explain(ctx context.Context, name string, call func(q *sqlcdb.Queries) error) error {
	c := &capture{}
	if err := call(sqlcdb.New(c)); !errors.Is(err, errCaptured) {
		return fmt.Errorf("%s: capture: %w", name, err)
	}
	runs, err := timed(reportRuns, func() error { return call(sqlcdb.New(r.db)) })
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	rows, err := r.db.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+c.sql, c.args...)
	if err != nil {
		return fmt.Errorf("%s: explain: %w", name, err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("%s: explain: %w", name, err)
	}
	plan := strings.Join(lines, "\n")
	seq := "no"
	if strings.Contains(plan, "Seq Scan on participants") {
		seq = "YES"
	}
	_, err = fmt.Fprintf(r.w, "### %s\n%s; sequential scan of participants: %s\n\n%s\n\n", name, spread(runs), seq, plan)
	return err
}

func (r *reporter) preview(ctx context.Context, label string, chatID int64) error {
	var members, notReady int
	runs, err := timed(reportRuns, func() error {
		pv, err := r.pg.Chats().EncryptionPreview(ctx, chatID)
		members, notReady = pv.Members, pv.NotReady
		return err
	})
	if err != nil {
		return fmt.Errorf("preview of %s: %w", label, err)
	}
	if _, err := fmt.Fprintf(r.w, "%s (chat %d): %d members, %d without setup; EncryptionPreview %s\n\n", label, chatID, members, notReady, spread(runs)); err != nil {
		return err
	}
	return r.explain(ctx, "ListNotReadyMembers, "+label, func(q *sqlcdb.Queries) error {
		_, err := q.ListNotReadyMembers(ctx, chatID)
		return err
	})
}

func (r *reporter) peers(ctx context.Context, label string, viewer int64, members []int64) error {
	checks := []struct {
		name string
		call func(q *sqlcdb.Queries) error
	}{
		{"ChangedE2EEDeviceListUsers", func(q *sqlcdb.Queries) error {
			_, err := q.ChangedE2EEDeviceListUsers(ctx, sqlcdb.ChangedE2EEDeviceListUsersParams{ViewerID: viewer, Since: 0, Upto: 1 << 62})
			return err
		}},
		{"E2EEPeers", func(q *sqlcdb.Queries) error {
			_, err := q.E2EEPeers(ctx, sqlcdb.E2EEPeersParams{ViewerID: viewer, UserIds: members})
			return err
		}},
		{"ListE2EEPeersOfUser", func(q *sqlcdb.Queries) error {
			_, err := q.ListE2EEPeersOfUser(ctx, viewer)
			return err
		}},
	}
	for _, c := range checks {
		if err := r.explain(ctx, c.name+", viewer "+label, c.call); err != nil {
			return err
		}
	}
	return nil
}

func (r *reporter) inbox(ctx context.Context) error {
	var entries, bytes, table, database int64
	if err := r.db.QueryRow(ctx, `SELECT count(*), coalesce(sum(size_bytes), 0), pg_total_relation_size('e2ee_to_device'),
		pg_database_size(current_database()) FROM e2ee_to_device`).Scan(&entries, &bytes, &table, &database); err != nil {
		return fmt.Errorf("inbox: %w", err)
	}
	if _, err := fmt.Fprintf(r.w, "All inboxes: %d entries, %s of content; table e2ee_to_device %s on disk; database %s. Cap per device: %d entries, %s.\n\n",
		entries, mib(bytes), mib(table), mib(database), inboxEntries, mib(inboxBytes)); err != nil {
		return err
	}
	for _, q := range []struct{ label, sql string }{
		{"Fullest devices", `SELECT count(*), sum(size_bytes) FROM e2ee_to_device GROUP BY session_id ORDER BY 2 DESC, 1 DESC LIMIT 5`},
		{"Fullest users (all their devices together)", `SELECT count(*), sum(t.size_bytes) FROM e2ee_to_device t JOIN e2ee_devices d USING (session_id)
			GROUP BY d.user_id ORDER BY 2 DESC, 1 DESC LIMIT 5`},
	} {
		rows, err := r.db.Query(ctx, q.sql)
		if err != nil {
			return fmt.Errorf("%s: %w", q.label, err)
		}
		type size struct{ n, b int64 }
		sizes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (size, error) {
			var s size
			return s, row.Scan(&s.n, &s.b)
		})
		if err != nil {
			return fmt.Errorf("%s: %w", q.label, err)
		}
		if _, err := fmt.Fprintf(r.w, "%s:\n", q.label); err != nil {
			return err
		}
		for _, s := range sizes {
			if _, err := fmt.Fprintf(r.w, "- %d entries, %s\n", s.n, mib(s.b)); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(r.w); err != nil {
			return err
		}
	}
	return nil
}

func mib(b int64) string { return strconv.FormatFloat(float64(b)/(1<<20), 'f', 2, 64) + " MiB" }

func (r *reporter) run(ctx context.Context, seed e2eeSeed) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("read-only transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	r.db = tx
	if len(seed.Senders) == 0 {
		return errors.New("the seed file lists no senders: run the seed with -e2ee-group first")
	}
	owner, err := strconv.ParseInt(seed.Senders[0].ID, 10, 64)
	if err != nil {
		return fmt.Errorf("owner id: %w", err)
	}
	group, err := strconv.ParseInt(seed.EncryptedGroupID, 10, 64)
	if err != nil {
		return fmt.Errorf("encrypted group id: %w", err)
	}
	var member int64
	if err := r.db.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, fmt.Sprintf(allMembersFormat, 0)).Scan(&member); err != nil {
		return fmt.Errorf("first silent member: %w", err)
	}
	rows, err := r.db.Query(ctx, `SELECT user_id FROM participants WHERE chat_id = $1 ORDER BY user_id`, group)
	if err != nil {
		return err
	}
	members, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(r.w, "# E2EE load checks\n\n## L54: encryption preview\n\n"); err != nil {
		return err
	}
	if err := r.preview(ctx, "encrypted group", group); err != nil {
		return err
	}
	if seed.SwitchGroupID != "" {
		sw, err := strconv.ParseInt(seed.SwitchGroupID, 10, 64)
		if err != nil {
			return fmt.Errorf("switch group id: %w", err)
		}
		if err := r.preview(ctx, "switch group", sw); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(r.w, "## L59: peer queries (%d members)\n\n", len(members)); err != nil {
		return err
	}
	if err := r.peers(ctx, "silent member", member, members); err != nil {
		return err
	}
	if err := r.peers(ctx, "owner", owner, members); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(r.w, "## L63: to-device inboxes\n\n"); err != nil {
		return err
	}
	return r.inbox(ctx)
}

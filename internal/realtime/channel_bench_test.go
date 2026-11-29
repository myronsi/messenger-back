package realtime

import (
	"context"
	"testing"

	"github.com/myronsi/messenger-back/internal/ids"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/store/scylla"
	"github.com/myronsi/messenger-back/internal/testenv"
	"github.com/myronsi/messenger-back/internal/users"
)

func BenchmarkChannelPostTo10000Subscribers(b *testing.B) {
	const subscribers, onlineShare = 10000, 10
	pg := testenv.Postgres(b)
	rs, prefix := testenv.Redis(b)
	ctx := context.Background()
	owner, err := pg.Users().Register(ctx, "owner", "Owner", "hash")
	if err != nil {
		b.Fatal(err)
	}
	ch, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner.ID, Name: "News", Mode: postgres.ModeChannel})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := pg.Pool().Exec(ctx, `INSERT INTO users (username, display_name, password_hash)
		SELECT 'sub' || g, 'Sub', 'x' FROM generate_series(1, $1::int) g`, subscribers-1); err != nil {
		b.Fatal(err)
	}
	if _, err := pg.Pool().Exec(ctx, `INSERT INTO participants (chat_id, user_id) SELECT $1, id FROM users WHERE username LIKE 'sub%'`, ch.ID); err != nil {
		b.Fatal(err)
	}
	members, err := pg.Sharing().MemberIDs(ctx, ch.ID)
	if err != nil || len(members) != subscribers {
		b.Fatalf("members: %d %v", len(members), err)
	}
	bus, err := redis.NewBus(rs.Client(), redis.BusOptions{Prefix: prefix, Handler: func(int64, []byte) {}})
	if err != nil {
		b.Fatal(err)
	}
	online := func(_ context.Context, userIDs ...int64) (map[int64]bool, error) {
		out := make(map[int64]bool, len(userIDs))
		for _, uid := range userIDs {
			out[uid] = uid%onlineShare == 0
		}
		return out, nil
	}
	gen, _ := ids.NewGenerator(1)
	f := NewFanout(FanoutDeps{Bus: bus, Directory: users.NewDirectory(pg, nil, "/api/v2"), Store: pg, IDs: gen, BasePath: "/api/v2", Online: online})
	text := "Today's news"
	post := scylla.Message{ChatID: ch.ID, ID: 30, SenderID: &owner.ID, Type: scylla.TypeText, Content: &text}

	b.Run("per_subscriber", func(b *testing.B) {
		for b.Loop() {
			f.MessageCreated(ctx, post, members, "tmp")
		}
	})
	b.Run("render_once_online_only", func(b *testing.B) {
		for b.Loop() {
			f.ChannelPostCreated(ctx, post, members, "tmp")
		}
	})
}

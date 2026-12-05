package notifications

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/emoji"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const (
	SetupNeededKind     = "e2ee_setup_needed"
	setupNeededLifetime = 24 * time.Hour
	setupNeededTimeout  = 2 * time.Minute
	setupConcurrency    = 8
)

type SetupDevices interface {
	Preferences(ctx context.Context, userID int64) (postgres.NotificationPreferences, error)
	UserDevices(ctx context.Context, userID int64) ([]postgres.NotificationDevice, error)
	RemoveDevice(ctx context.Context, id uuid.UUID) error
}

type SetupPusher struct {
	Devices SetupDevices
	Sender  Delivery
	Log     *slog.Logger
	Now     func() time.Time
	Base    context.Context
	Group   *sync.WaitGroup
}

func (s *SetupPusher) SetupNeeded(_ context.Context, n chats.SetupNotice) {
	if len(n.UserIDs) == 0 {
		return
	}
	base := s.Base
	if base == nil {
		base = context.Background()
	}
	run := func() {
		ctx, cancel := context.WithTimeout(base, setupNeededTimeout)
		defer cancel()
		s.deliverAll(ctx, n)
	}
	if s.Group != nil {
		s.Group.Go(run)
		return
	}
	go run()
}

func (s *SetupPusher) deliverAll(ctx context.Context, n chats.SetupNotice) {
	slots := make(chan struct{}, setupConcurrency)
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, uid := range n.UserIDs {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := s.deliver(ctx, n, uid); err != nil && ctx.Err() == nil {
				s.Log.WarnContext(ctx, "setup needed push failed", "chat_id", n.ChatID, "error", err)
			}
		})
	}
}

func (s *SetupPusher) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func SetupNeededPayload(n chats.SetupNotice, userID int64, prefs postgres.NotificationPreferences, now time.Time) Payload {
	p := Payload{
		Title: "Messenger", Body: "A group turned on end-to-end encryption. Finish setup to read new messages.",
		ChatID: strconv.FormatInt(n.ChatID, 10), UserID: strconv.FormatInt(userID, 10), Sound: prefs.Sound,
		ExpiresAt: now.Add(setupNeededLifetime).Unix(), Kind: SetupNeededKind, ChatType: string(postgres.ChatGroup),
	}
	if prefs.Previews && n.ChatName != "" {
		p.Preview, p.Title = true, emoji.Plain(n.ChatName)
		p.Body = "End-to-end encryption is on. Finish setup to read new messages."
		if n.ActorName != "" {
			p.Body = emoji.Plain(n.ActorName) + " turned on end-to-end encryption. Finish setup to read new messages."
		}
	}
	return p
}

func (s *SetupPusher) deliver(ctx context.Context, n chats.SetupNotice, userID int64) error {
	prefs, err := s.Devices.Preferences(ctx, userID)
	if err != nil {
		return err
	}
	if !prefs.Enabled {
		return nil
	}
	devices, err := s.Devices.UserDevices(ctx, userID)
	if err != nil {
		return err
	}
	p := SetupNeededPayload(n, userID, prefs, s.now())
	var failed error
	for _, d := range devices {
		err := s.Sender.Send(ctx, d, p)
		if errors.Is(err, ErrUnregistered) {
			err = s.Devices.RemoveDevice(ctx, d.ID)
		}
		if err != nil && !errors.Is(err, ErrUnavailable) {
			failed = err
		}
	}
	return failed
}

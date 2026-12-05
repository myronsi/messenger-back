package realtime

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/redis"
)

// conn is one WebSocket of a user.
type conn struct {
	gw        *Gateway
	ws        *websocket.Conn
	userID    int64
	sessionID uuid.UUID
	seq       uint64

	send chan []byte
	in   chan inbound
	// done is closed when the connection is finished.
	done      chan struct{}
	closeOnce sync.Once
	// overflowed is set by the first enqueue that found the buffer full, so only one close is started.
	overflowed atomic.Bool
	// flushThenClose, once set, closes the connection after everything queued was written.
	flushMu        sync.Mutex
	flushThenClose *closeReason
}

type inbound struct {
	ev    clientEvent
	reply []byte
}

const eventQueue = 64

type closeReason struct {
	code   websocket.StatusCode
	reason string
}

var _ Conn = (*conn)(nil)

func newConn(g *Gateway, ws *websocket.Conn, userID int64, sessionID uuid.UUID) *conn {
	return &conn{
		gw: g, ws: ws, userID: userID, sessionID: sessionID,
		send: make(chan []byte, g.o.SendBuffer), in: make(chan inbound, eventQueue), done: make(chan struct{}),
	}
}

// enqueue queues an event without blocking. A client that cannot keep up is disconnected (it reconnects and
// catches up through REST) instead of slowing down everybody who shares a chat with it.
func (c *conn) enqueue(b []byte) {
	select {
	case <-c.done:
	case c.send <- b:
	default:
		if c.overflowed.CompareAndSwap(false, true) {
			c.gw.o.Metrics.WebSocketSlowClose()
			go c.Close(int(websocket.StatusTryAgainLater), "too slow") //nolint:errcheck // best effort
		}
	}
}

// closeAfterFlush closes the connection once the queued events are written.
func (c *conn) closeAfterFlush(code int, reason string) {
	c.flushMu.Lock()
	c.flushThenClose = &closeReason{websocket.StatusCode(code), reason}
	c.flushMu.Unlock()
	c.enqueue(nil) // wakes the writer
}

// sendThenClose gives a security notice a bounded chance to reach the writer
// before revoking the socket, even when its outgoing buffer is temporarily full.
func (c *conn) sendThenClose(notice []byte, code int, reason string) {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-c.done:
		return
	case <-timer.C:
		_ = c.Close(code, reason)
		return
	case c.send <- notice:
	}
	c.flushMu.Lock()
	c.flushThenClose = &closeReason{websocket.StatusCode(code), reason}
	c.flushMu.Unlock()
	select {
	case <-c.done:
		return
	case <-timer.C:
		_ = c.Close(code, reason)
		return
	case c.send <- nil:
	}
	// The marker only wakes the writer. Keep the deadline active until the
	// socket actually closes, since a slow write or new queued events can delay it.
	select {
	case <-c.done:
	case <-timer.C:
		_ = c.Close(code, reason)
	}
}

// Close implements Conn: it sends a close frame and ends the connection.
func (c *conn) Close(code int, reason string) error {
	var err error
	c.closeOnce.Do(func() {
		close(c.done)
		err = c.ws.Close(websocket.StatusCode(code), reason)
	})
	return err
}

// run serves the connection until it closes.
func (c *conn) run() {
	defer func() { _ = c.Close(int(websocket.StatusNormalClosure), "") }()
	var wg sync.WaitGroup
	wg.Go(c.writeLoop)
	wg.Go(c.pingLoop)
	wg.Go(c.handleLoop)
	c.readLoop()
	_ = c.Close(int(websocket.StatusNormalClosure), "")
	wg.Wait()
}

func (c *conn) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case b := <-c.send:
			if b == nil {
				if c.closeIfFlushed() {
					return
				}
				continue
			}
			ctx, cancel := context.WithTimeout(c.gw.ctx, writeTimeout)
			err := c.ws.Write(ctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				_ = c.Close(int(websocket.StatusGoingAway), "")
				return
			}
			if c.closeIfFlushed() {
				return
			}
		}
	}
}

func (c *conn) closeIfFlushed() bool {
	c.flushMu.Lock()
	fc := c.flushThenClose
	c.flushMu.Unlock()
	if fc == nil || len(c.send) != 0 {
		return false
	}
	_ = c.Close(int(fc.code), fc.reason)
	return true
}

// pingLoop pings the client and, every other ping, re-checks the session: a revocation whose broadcast was
// lost (Redis unavailable) still ends the socket.
func (c *conn) pingLoop() {
	t := time.NewTicker(c.gw.o.PingInterval)
	defer t.Stop()
	for n := 1; ; n++ {
		select {
		case <-c.done:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(c.gw.ctx, writeTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				_ = c.Close(int(websocket.StatusGoingAway), "ping timeout")
				return
			}
			if n%2 == 0 && !c.gw.sessionActive(c) {
				_ = c.Close(CloseInvalidTicket, "session ended")
				return
			}
		}
	}
}

func (c *conn) readLoop() {
	for {
		typ, frame, err := c.ws.Read(c.gw.ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			if !c.queue(inbound{reply: c.errorEvent("", 0, "invalid_request", "events are JSON text frames")}) {
				return
			}
			continue
		}
		ev, err := decodeClientEvent(frame)
		if err != nil {
			var pe *protocolError
			if errors.As(err, &pe) && !c.queue(inbound{reply: c.errorEvent(pe.ClientTempID, pe.ChatID, pe.Code, pe.Msg)}) {
				return
			}
			continue
		}
		if !c.queue(inbound{ev: ev}) {
			return
		}
	}
}

func (c *conn) queue(item inbound) bool {
	select {
	case <-c.done:
		return false
	case c.in <- item:
		return true
	default:
		_ = c.Close(int(websocket.StatusTryAgainLater), "too many events")
		return false
	}
}

func (c *conn) handleLoop() {
	for {
		select {
		case <-c.done:
			return
		case item := <-c.in:
			if item.reply != nil {
				c.reply(item.reply)
				continue
			}
			c.handle(item.ev)
		}
	}
}

func (c *conn) reply(b []byte) {
	if b != nil {
		c.enqueue(b)
	}
}

func (c *conn) errorEvent(clientTempID string, chatID int64, code, msg string) []byte {
	raw, _ := c.gw.o.Fanout.encode("error", chatID, map[string]any{"code": code, "message": msg}, clientTempID)
	return raw
}

func (c *conn) ack(ev clientEvent, data any) []byte {
	raw, _ := c.gw.o.Fanout.encode("ack", ev.ChatID, data, ev.ClientTempID)
	return raw
}

func (c *conn) sendRequest(ev clientEvent) messages.SendRequest {
	return messages.SendRequest{
		ChatID: ev.ChatID, SenderID: c.userID, ClientTempID: ev.ClientTempID, Type: ev.Message.Type,
		Content: ev.Message.Content, AttachmentID: ev.Message.AttachmentID, AlbumIDs: ev.Message.AlbumIDs, Parts: ev.Message.Parts,
		ReplyTo: ev.Message.ReplyTo, ThreadRootID: ev.Message.ThreadRootID,
		Encrypted: ev.Message.Encrypted, SessionID: c.sessionID, Mentions: ev.Message.Mentions, MentionsAll: ev.Message.MentionsAll,
		FrankingCommitment: ev.Message.Commitment, ForwardedFrom: ev.Message.Forwarded,
	}
}

// rate returns the limit an event counts against.
func rate(typ string) redis.Rate {
	switch typ {
	case "message", "resend":
		return RateSend
	case "typing":
		return RateTyping
	}
	return RateOther
}

// handle runs one client event. Events of one connection are handled in order.
func (c *conn) handle(ev clientEvent) {
	start, outcome := time.Now(), "ack"
	defer func() { c.gw.o.Metrics.WebSocketEvent(ev.Type, outcome, time.Since(start)) }()
	ctx, cancel := context.WithTimeout(c.gw.ctx, eventTimeout)
	defer cancel()
	subject := strconv.FormatInt(c.userID, 10)
	// The limiter fails closed: without Redis no event is handled.
	res, err := c.gw.o.Limiter.Allow(ctx, rate(ev.Type), subject)
	if err != nil || !res.Allowed {
		outcome = "rate_limited"
		if ev.Type == "typing" { // typing is not acknowledged; excess indicators are simply dropped
			outcome = "dropped"
			return
		}
		cause := messages.ErrRateLimited
		if err != nil {
			outcome = "error"
			cause = messages.ErrUnavailable
			c.gw.o.Log.WarnContext(ctx, "rate limiter unavailable", "error", err)
			c.reply(c.errorEvent(ev.ClientTempID, ev.ChatID, "internal_error", "something went wrong, try again"))
		} else {
			c.reply(c.errorEvent(ev.ClientTempID, ev.ChatID, "rate_limited", "too many events, slow down"))
		}
		if ev.Type == "message" {
			c.gw.o.Messages.KeepUnsent(ctx, c.sendRequest(ev), cause)
		}
		return
	}
	svc := c.gw.o.Messages
	var data any = struct{}{}
	switch ev.Type {
	case "message":
		var sent messages.Sent
		sent, err = svc.Send(ctx, c.sendRequest(ev))
		if err == nil {
			data = map[string]any{"message_id": idString(sent.Message.ID), "created_at": sent.Message.CreatedAt.UTC()}
		}
	case "resend":
		err = svc.Resend(ctx, c.userID, ev.ChatID, ev.Target.MessageID)
	case "edit":
		if ev.Edit.Encrypted != nil {
			_, err = svc.EditEncrypted(ctx, c.userID, ev.ChatID, ev.Edit.MessageID, messages.EncryptedEdit{
				Envelope: *ev.Edit.Encrypted, SessionID: c.sessionID, Mentions: ev.Edit.Mentions, MentionsAll: ev.Edit.MentionsAll,
				FrankingCommitment: ev.Edit.Commitment,
			})
		} else {
			_, err = svc.Edit(ctx, c.userID, ev.ChatID, ev.Edit.MessageID, ev.Edit.Content)
		}
	case "delete":
		err = svc.Delete(ctx, c.userID, ev.ChatID, ev.Delete.MessageID, ev.Delete.Scope)
	case "read":
		_, err = svc.Read(ctx, c.userID, ev.ChatID, ev.Target.MessageID)
	case "thread_open", "thread_close":
		err = svc.WatchThread(ctx, c.userID, ev.ChatID, ev.Target.MessageID, ev.Type == "thread_open")
	case "reaction_add", "reaction_remove":
		rx := ev.Reaction
		switch {
		case rx.Encrypted != nil:
			var id int64
			id, err = svc.ReactEncrypted(ctx, c.userID, ev.ChatID, rx.MessageID, messages.EncryptedReaction{
				Envelope: *rx.Encrypted, SessionID: c.sessionID, FrankingCommitment: rx.Commitment,
			})
			if err == nil {
				data = map[string]any{"reaction_id": idString(id)}
			}
		case rx.ReactionID != 0:
			err = svc.RemoveEncryptedReaction(ctx, c.userID, ev.ChatID, rx.MessageID, rx.ReactionID)
		default:
			err = svc.React(ctx, c.userID, ev.ChatID, rx.MessageID, rx.Emoji, ev.Type == "reaction_add")
		}
	case "typing":
		outcome = "handled"
		_ = svc.Typing(ctx, c.userID, ev.ChatID, ev.Typing.IsTyping, ev.Typing.Action)
		return
	}
	if err != nil {
		outcome = "error"
		if action, ok := moderation.Restriction(err); ok {
			outcome = "restricted"
			raw, _ := c.gw.o.Fanout.encode("error", ev.ChatID, map[string]any{"code": "account_restricted", "message": "your account status does not allow this", "restriction": action}, ev.ClientTempID)
			c.reply(raw)
			return
		}
		code, msg := errorCode(err)
		if code == "internal_error" {
			c.gw.o.Log.WarnContext(ctx, "client event failed", "type", ev.Type, "error", err)
		}
		errData := map[string]any{"code": code, "message": msg}
		var field *messages.FieldForbiddenError
		if errors.As(err, &field) {
			errData["message"], errData["field"] = field.Message, field.Field
		}
		raw, _ := c.gw.o.Fanout.encode("error", ev.ChatID, errData, ev.ClientTempID)
		c.reply(raw)
		return
	}
	c.reply(c.ack(ev, data))
}

// errorCode maps service errors to the contract's codes. Messages never contain message content.
func errorCode(err error) (code, msg string) {
	switch {
	case errors.Is(err, messages.ErrNotFound):
		return "not_found", "the chat or message does not exist"
	case errors.Is(err, messages.ErrForbidden):
		return "forbidden", "not allowed"
	case errors.Is(err, messages.ErrBlocked):
		return "blocked_by_user", "one of you blocked the other"
	case errors.Is(err, messages.ErrInvalid):
		return "validation_failed", err.Error()
	case errors.Is(err, messages.ErrRateLimited):
		return "rate_limited", err.Error()
	case errors.Is(err, messages.ErrChatEncrypted):
		return "chat_encrypted", "the chat is end-to-end encrypted"
	case errors.Is(err, messages.ErrChatNotEncrypted):
		return "chat_not_encrypted", "the chat is not end-to-end encrypted"
	case errors.Is(err, messages.ErrLimit):
		return "limit_reached", err.Error()
	case errors.Is(err, messages.ErrConflict):
		return "conflict", err.Error()
	}
	return "internal_error", "something went wrong, try again"
}

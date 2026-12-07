# Polls, contacts, locations and group system lines

Contract 2.1.0-alpha.47. Migrations: PostgreSQL `000058_message_types`, ScyllaDB `000007_message_payload`.

## Message types

| Type | Sent with | Stored | `content` (for older clients) |
|---|---|---|---|
| `poll` | `poll` (`PollCreate`) | PostgreSQL `polls` and `poll_votes` | `📊 <question>` |
| `contact` | `contact.user_id` | ScyllaDB `messages.payload` `{"user_id":"…"}` | `👤 @<username>` |
| `location` | `location` (`LocationCreate`) | ScyllaDB `messages.payload` `{"lat","lon","accuracy_m","title","sig"}` | `📍 <title> <OpenStreetMap link>` |

- The three types are sent over REST only (`POST /chats/{chat_id}/messages`), like stickers. They have no content,
  attachment, sticker or drawings in the request; the server writes the summary into `content`. Older clients show
  every unknown type as a text bubble with `content`, and the moderation console shows it as text.
- They cannot be edited. Reply, forward, pin and delete work as for any message.
- Mentions and link previews are never made from them. Search indexes the poll question and options and the place
  name, never contacts. Pushes carry `content_type` `poll`, `contact` or `location` (see
  [notifications.md](notifications.md)).
- Deleting a message for everyone, clearing the history for everyone and removal by moderation delete the poll and
  its votes; `payload` is cleared with the content.
- Encrypted chats ([e2ee-chats.md](e2ee-chats.md)) take polls only as sealed polls (see below), and no contacts or locations. A sticker there is the envelope only,
  with no `sticker_id`, attachment or emoji ([e2ee-chats.md](e2ee-chats.md#stickers)); forwards are new envelopes with `forwarded_from`.

## Polls

- Any member who may send may create a poll: 2 to 10 options of at most 100 characters that differ ignoring case,
  a question of at most 300. `multiple_answers`, `anonymous` (default `true`), `quiz` (`correct_option`,
  `explanation` up to 200; not with `multiple_answers`) and `close_at` (5 minutes to 30 days ahead).
- `Poll` is rendered per viewer (`messages.PollViewFor`): counts, `total_voters`, `is_correct` and `explanation`
  only once the viewer voted, created the poll, or the poll is closed. `can_close` for the creator and, in groups,
  the owner and admins.
- `PUT …/poll/votes` replaces the caller's votes in one transaction that locks the poll row
  (`internal/store/postgres/polls.go`): `409 poll_closed` after closing, `409 quiz_answered` for a second quiz
  answer, `422` for indexes out of range or two answers in a single-answer poll. The same vote again changes
  nothing. A change raises `version`, sends `poll_updated` (rendered per recipient, `realtime.Fanout.PollChanged`)
  and records a `poll` sync change, which `GET /sync/changes` turns into `message_updated`.
- In channels (up to 10,000 subscribers) a vote does not render the poll for every member. `poll_updated` goes only
  to the voter's own sessions, and the poll is queued for `poll_counts`: every 10 s (with `post_stats`,
  `realtime.Fanout.FlushPostStats`) each changed poll is rendered once and sent to the online subscribers who see
  its results (they voted or created it, or the poll is closed). Closing a poll still sends `poll_updated` to
  everyone. Rendering a poll loads only the recipients' own votes and roles.
- `GET …/poll/voters` lists voters of one option, newest vote first, only for public polls whose results the caller
  sees. Anonymous votes are stored with the voter (one vote per member, changing it), but no one else sees them.
- Every API instance runs `RunPollCloser` every 30 s: it closes due polls with `FOR UPDATE SKIP LOCKED` (so
  instances never close one twice) and sends `poll_updated`. A poll whose `close_at` has passed is shown as closed
  even before that.
- A forwarded poll is a new poll with the same question, options and settings, without votes or closing time.

## Sealed polls (encrypted chats)

The server never learns the question, the options, how many there are, whether several answers are allowed, anyone's
choice, the counts or the quiz answer. The design is `e2ee-polls-design-2026-12.md` (K1-K3).

- **Send:** `type: poll` with `encrypted` (the poll is inside the Megolm envelope) and `sealed_poll`: `anonymous`
  (default `true`), `quiz`, `close_at` (5 minutes to 30 days ahead) and, with a quiz and only then, `reveal_key`
  (43 characters of base64url). The row in `polls` has `encrypted = true`, no question, no options, no correct
  option and no explanation (a check enforces this shape); `content` stays `null`.
- **Votes:** `PUT …/poll/sealed-vote` with `{ciphertext}` stores one ciphertext per member in `poll_sealed_votes`
  (80 bytes as base64, 107 or 108 characters; other sizes `422`); a new one replaces the old, `{ciphertext: null}`
  takes the vote back and leaves an empty entry so apps see the change. `409 poll_closed` after closing,
  `409 quiz_answered` for a second quiz vote (the same ciphertext again changes nothing; taking a quiz vote back is
  refused). Every change raises the poll's `version`, and the entry keeps that version.
- **Visibility (K1):** `GET …/poll/sealed-votes?after=<version>` answers the entries changed after that version,
  ordered by slot, only to a member who voted, the creator, or anyone once the poll is closed; others get
  `visible: false`. The same rule gives out `total_voters` and the quiz `reveal_key` in `Message.sealed_poll` and in
  the votes answer, so a modified app learns the quiz answer only by spending its one vote.
- **Anonymous polls:** entries carry only `slot = HMAC-SHA-256(slot key, poll message id ‖ voter id)` cut to 16 bytes
  (unpadded base64url). The slot key is HKDF-SHA-256 over `JWT_SECRET` with the label `messenger poll slots v1`, so
  there is no new setting; the first slot of a voter is kept for the poll, so a later key change does not move it.
  Rotating `JWT_SECRET` is therefore safe for existing polls. Anonymity holds against members and apps, not against
  the server: `poll_sealed_votes` stores `voter_id` next to the slot, and anyone who knows `JWT_SECRET` and can see
  a poll's slots can compute the slot of every member id and so link slots to voters. Protect `JWT_SECRET` like
  the database. Public polls carry `voter_id` instead.
- **Updates (K3):** `poll_updated` carries `sealed_poll` instead of `poll`. For anonymous polls in groups a vote only
  queues the poll; the 10 s `post_stats` flush (`realtime.Fanout.FlushPostStats`) sends one `poll_updated` per
  changed poll to every member. Direct chats, public polls and closing stay instant.
- **Refusals:** `PUT …/poll/votes` and `GET …/poll/voters` answer `409 chat_encrypted` for sealed polls; an envelope
  edit of a poll answers `403` (only text and file messages can be edited).
- **Closing** by hand and by `RunPollCloser` works on the cleartext row as for other polls.
- **Deleting** the poll for everyone, clearing the history for everyone, removal by moderation and deleting the chat
  delete the `polls` row, and with it (`ON DELETE CASCADE`) the sealed votes and the reveal key.
- Votes of a member who left stay, like reactions.

## Contacts

The sender may share any user whose profile they can open (`users.Directory.ForViewer`: not deleted, findable or
sharing a chat), including themselves; otherwise `403`. Each recipient sees the shared user as their own privacy
view allows at the time they load the message, not as they were when it was sent. `contact.user` is `null` when the
account is gone. Chat-list previews leave `contact` and `poll` out.

## Locations

Coordinates are rounded to 6 decimals. The map image URL is signed with `maps.Signer` at send time; see
[maps.md](maps.md).

## Group system lines

| Kind | Posted by | Fields |
|---|---|---|
| `group_renamed` | `PATCH /groups/{chat_id}` with a different name | `old_name`, `new_name` |
| `group_avatar_changed` | `PUT /groups/{chat_id}/avatar`; `DELETE /groups/{chat_id}/avatar` when there was a photo | `avatar_removed` |
| `owner_transferred` | `POST /groups/{chat_id}/transfer-owner` | `actor` the previous owner, `target` the new one |

Like all system lines they send no push and do not count as unread.

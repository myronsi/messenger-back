# Internal API

Endpoints for other services of the operator, first of all the moderation service (repository
`messenger-moderation`). They are not part of the public contract in `api/` and are never reachable from the
internet.

## Listener

| Setting | Meaning |
|---|---|
| `INTERNAL_ADDR` | Address of the internal listener inside the API process, for example `:8082`. Empty (default): no listener. |
| `INTERNAL_TOKEN` | Shared service token, at least 32 characters. Required when `INTERNAL_ADDR` is set. |

- The port is **not published** in `deploy/go/compose.yaml`. Other containers reach it over a Docker network
  (`http://api:8082` from a container attached to the stack's network).
- Every request must send `Authorization: Bearer <INTERNAL_TOKEN>`; anything else gets `401`. The comparison
  takes constant time; rejected requests are logged with method and route only.
- Responses are JSON with `Cache-Control: no-store`.
- Generate the token once with `openssl rand -base64 48` and give the same value to the moderation service.

## Routes

All routes start with `/internal/v1`.

| Route | Purpose | Added in |
|---|---|---|
| `GET /ping` | `{"service":"messenger-api","version":"…"}`; lets the moderation service check the token and the connection | M0 |
| `POST /users/{user_id}/status` | Set an account status as a person on the moderation team: `{"status", "reason_code", "reason_text", "staff_ref"?}` → `{"before", "after"}` (each like the `account_status` event) | M2 |
| `POST /users/{user_id}/reports/dismiss` | Dismiss the account's active reports, all of them or `{"reporter_ids": ["…"]}`; the status is recomputed → `{"dismissed", "before", "after"}` | M2 |
| `POST /packs/{kind}/{pack_id}/hide`, `POST /packs/{kind}/{pack_id}/unhide` | Hide or restore a pack; `kind` is `sticker_pack` or `emoji_pack`; unhiding clears its reports → `{"changed"}` | M2 |
| `DELETE /users/{user_id}` | Delete an account like `DELETE /me` without the password: every session ends, chats are cleaned up, `user.deleted` is emitted → `{"deleted": true}` | M2 |
| `GET /pack-images/{attachment_id}` | The image file of a sticker or custom emoji that belongs to a pack (no other files), for the console's pack page; a `302` to a short-lived storage URL when signed URLs are on | M2 |
| `GET /stats/usage?day=YYYY-MM-DD` | Counts for the daily statistics of the moderation service: `active_day` (accounts with a session used since 00:00 UTC of the day), `active_30d` (accounts with a session used in the 30 days before the end of the day, or before now for today), `storage_bytes` (stored files plus their converted versions, from `attachments.size` and `attachments.variants`), `as_of`. Only totals, no ids. `400` (`field`: `day`) for a malformed or future day | M5 |
| `POST /chats/{chat_id}/messages/{message_id}/remove` | Removes a message on a moderation decision, see below | M3 |
| `GET /channel-tag-blocklist` | The tags no channel may use → `{"items": [{"tag", "staff_ref", "created_at"}]}` (at most 1000, by tag) | channels |
| `PUT /channel-tag-blocklist/{tag}` | Block a tag (cleaned like a channel tag), optional `{"staff_ref"}`; it is removed from every channel at once → `{"tag", "removed_from_channels"}` | channels |
| `DELETE /channel-tag-blocklist/{tag}` | Allow a tag again → `{"tag", "removed"}` | channels |
| `GET /channels/{chat_id}` | A channel as staff see it and its last 100 staff actions, see below | channels |
| `POST /channels/{chat_id}/actions` | A staff action on a whole channel, see below | channels |
| `GET /content-reports/{report_id}/files` | The kept files of a reported encrypted media message, see below | E2EE M3 |
| `GET /content-reports/{report_id}/files/{n}` | One of them, decrypted while it streams | E2EE M3 |
| `DELETE /content-reports/{report_id}/files` | Release them after the decision → `{"released"}` | E2EE M3 |

Rules and effects of the M2 actions (staff decisions, reporter notices): [moderation.md](moderation.md#staff-decisions).
IDs are decimal strings in paths and bodies. Errors are JSON `{"error", "field"?, "message"?}`:

| Status | `error` | When |
|---|---|---|
| `400` | `invalid_request` | Bad id, bad JSON, an unknown field, or a value the rules refuse (`field` names it: `status`, `reason_code`, `reason_text`, `staff_ref`, `reporter_ids`, `kind`, `message_id` for a system message) |
| `403` | `forbidden` | Hiding a built-in sticker pack |
| `404` | `not_found` | Unknown or deleted user or pack, or a message that does not exist in that chat |
| `503` | `unavailable` | A database did not answer; retry after `Retry-After` seconds |

Later milestones of the moderation plan add more actions here (send an in-app notice).

### Reported files

A report of an encrypted media message keeps the files of the reported message for moderators while the report is
open ([e2ee-media.md](e2ee-media.md#reported-files)).

- `GET /internal/v1/content-reports/{report_id}/files` → `{"files": [{"n", "attachment_id", "kind", "filename",
  "content_type", "size", "state", "checked_at"}]}`, `n` from 0 to 9 in the order of the message. `state` is
  `checking` until the worker compared the hash, then `verified` or `failed`.
- `GET /internal/v1/content-reports/{report_id}/files/{n}` streams the decrypted file of a `verified` row. Images,
  audio and video in the types the API serves inline are sent `inline` with their type; anything else as an
  `application/octet-stream` download. Always with `X-Content-Type-Options: nosniff`, a sandbox
  `Content-Security-Policy`, `Cache-Control: no-store`. Nothing decrypted is written to disk or cached. `409`
  `not_verified` for a row that is not verified or whose wrapping key is gone; `404` for an unknown row or a file
  that is no longer stored.
  It answers a single `Range` (`bytes=N-M`, `bytes=N-`, `bytes=-N`) with `206` and `Content-Range`, and `416` past
  the end, with `Accept-Ranges: bytes` on every answer. AES-CTR lets it start decrypting at any byte: it reads the
  stored object from that offset (`Range` on S3) and moves the counter to it, so a moderator seeking in a video
  does not download the whole file.
- `DELETE /internal/v1/content-reports/{report_id}/files` drops the rows and their wrapped keys. The moderation
  service calls it when it decides or closes the report; the 6-month purge drops what is left.

### Remove a message

`POST /internal/v1/chats/{chat_id}/messages/{message_id}/remove` with `{"reason_code": "spam", "reason_text": "…"}`.

- `reason_code` is a rule of the community guidelines: `spam`, `scam`, `harassment`, `impersonation`,
  `inappropriate_profile`, `illegal` or `other`. `reason_text` is what the sender reads, at most 1000 characters,
  may be empty.
- The message is deleted for everyone and keeps `removed_by_moderation` with the reason
  ([moderation.md](moderation.md#removed-by-moderation)): members see "Removed by moderation", only the sender
  gets the reason, live over the WebSocket and in the history.
- `200` `{"chat_id", "message_id", "sender_id", "reason_code", "reason_text", "already_removed"}`. Removing a
  message twice changes nothing: `already_removed` is `true` and the first reason is returned. Errors as in the
  table above; a system message is `400` with `field` `message_id`.
- The moderation service writes the audit entry (who, which report or case); the Messenger database only keeps
  the reason the sender sees. Find the ids in `content_reports` (`chat_id`, `message_id`).

### Staff actions on channels

`POST /internal/v1/channels/{chat_id}/actions` with `{"action", "reason_code", "reason_text"?, "staff_ref"?}`.
`reason_code` uses the same rules as removing a message; `reason_text` is at most 1000 characters, `staff_ref`
(the case or the staff member) at most 64.

| `action` | Effect | Undo |
|---|---|---|
| `remove_public_name` | Clears the public name (free for others at once) and sets `public_name_locked`: the owner gets `403` when setting a new one | `unlock_public_name` (the old name is not restored) |
| `suspend` | Members keep reading; nobody posts, edits or comments (`403`); the channel is not found by public name, invite link, search or preview, and nobody joins | `unsuspend` |
| `mark_sensitive` | Sets `sensitive_by_staff`: the channel is 18+ whatever the owner sets | `unmark_sensitive` |
| `remove_topics` | Removes the category (`"category": true`) and/or the given `"tags"` (at most 5, cleaned like channel tags). To keep a tag off every channel, use the tag blocklist | The owner sets topics again |

- Every action is idempotent and answers `200` `{"channel", "changed"}`; `changed` is `false` when the channel
  already was in that state. Every call is written to `channel_staff_actions`, also when nothing changed.
- `channel` is `{"chat_id", "name", "public_name", "category", "tags", "sensitive", "sensitive_by_staff",
  "suspended_at", "public_name_locked"}`. `GET /channels/{chat_id}` returns `{"channel", "actions"}`, the actions
  newest first: `{"id", "action", "reason_code", "reason_text", "detail", "staff_ref", "created_at"}`.
- Members see the change at once (a `group` update); apps show `suspended` and the 18+ label from `Group`.
- Errors as in the table above: an unknown `action` is `400` with `field` `action`; a chat that is not a channel is
  `404`.

## Read-only database user for the moderation service

The moderation service reads reports, users and moderation state straight from PostgreSQL with a user that can
only read. Create it once as the database owner (replace the password and the database name):

```sql
CREATE ROLE moderation_reader LOGIN PASSWORD '<random password>';
GRANT CONNECT ON DATABASE messenger TO moderation_reader;
GRANT USAGE ON SCHEMA public TO moderation_reader;
```

- The user gets **only the tables and columns a moderation feature needs**, never `ALL TABLES` and no default
  privileges, so password hashes, sessions, recovery data and messages stay out of reach. The exact grants per
  feature are listed in messenger-moderation's `docs/deploy.md` ("Read grants"); a change here that a
  moderation feature must read (a new table or column) needs a matching grant there.
- The moderation service keeps its own data in a separate database (`moderation`) owned by its own user; it
  never writes to the Messenger database. Changes go through the internal routes above.

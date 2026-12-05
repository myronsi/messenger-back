# Message store (ScyllaDB)

Messages, reactions and the messages a user does not see live in ScyllaDB; chats, members, read positions and
attachment metadata stay in PostgreSQL ([postgres-schema.md](postgres-schema.md)). The driver is
`scylladb/gocql` (the shard-aware fork); feature code depends on `scylla.MessageRepository`, so the store can be
swapped for Apache Cassandra (same CQL) or a fake in tests.

## IDs

Message IDs are 64-bit **Snowflake IDs** (`internal/ids`): 41 bits of milliseconds since 2024-01-01, 10 bits of
node, 12 bits of sequence. They sort by time and are unique across instances as long as every running instance
has its own node number. Generators issue no IDs for times before 2025-01-01, so every Snowflake ID is at least
`ids.MinSnowflake` (about 1.3e17); v1 message IDs are serial numbers far below that, so they are kept as they are,
always sort before the new ones, and `ids.IsSnowflake` tells the two apart. IDs travel as strings in JSON (they
exceed 2^53).

The node number comes from `NODE_ID` or a lease from Redis. The building blocks are here; the API uses them once
the gateway sends messages (#50):

- `redis.AcquireNode` writes `ids:node:{n}` with a random token of that acquisition; `Keep` renews it every 20 s.
- `ids:node:{n}:hw` is the node's high-water mark, the time of the newest ID any holder issued, written on every
  renewal and on release. A new holder calls `Generator.Resume` with it, so a handoff never repeats an ID, even
  in the same millisecond, after IDs borrowed from the future, or on a machine whose clock is behind.
- The generator is only valid for half the lease TTL after each successful renewal (`Generator.ValidUntil`). A
  process that was paused or cut off from Redis stops issuing IDs before its lease can expire and be taken over,
  and a lost lease stops the process.
- `ids:epoch` lives as long as Redis keeps its data. A lease that finds it missing (first start, or Redis lost its
  data and with it leases still in use) waits `NodeLease.Quarantine` (half the TTL plus 10 s) before the first
  ID, longer than any forgotten holder can still issue IDs.

With a fixed `NODE_ID` the operator guarantees uniqueness: never run two processes with the same number, and
keep the clock from stepping back across a restart.

## Tables

`migrations/scylla/000001_messages.up.cql`:

| Table | Key | Purpose |
|---|---|---|
| `messages` | `((chat_id, bucket), message_id DESC)` | the messages; `bucket` is the 10-day period of the message time, so a partition never grows without bound |
| `chat_buckets` | `(chat_id, bucket DESC)` | which buckets of a chat have messages, to page across empty periods |
| `message_locations` | `message_id` | chat and bucket of a message, to find it by id alone (v1 ids carry no time) |
| `message_reactions` | `((chat_id, message_id), reaction, user_id)` | one row per user and reaction, so concurrent reactions never overwrite each other |
| `message_reaction_envelopes` | `((chat_id, message_id), user_id, reaction_id)` | encrypted reactions: one stamped envelope per reaction, removed with the message ([e2ee-chats.md](e2ee-chats.md#reactions)) |
| `hidden_messages` | `((user_id, chat_id), message_id DESC)` | `deleted_for_me` or `not_delivered`; replaces the JSON arrays of v1 |
| `hidden_message_users` | `(chat_id, user_id)` | who hid messages in a chat, so deleting the chat finds their `hidden_messages` partitions |

`messages.payload` (migration `000007`) holds the JSON of a `contact` or `location` message; polls live in
PostgreSQL ([message-types.md](message-types.md)).

The bucket of a Snowflake ID is computed from the ID; a v1 message's bucket comes from its creation time and is
looked up in `message_locations`.

**Comments of channel posts** (migration `000008`) live apart from the timeline, so paging a channel never reads
them:

| Table | Key | Purpose |
|---|---|---|
| `thread_messages` | `((chat_id, lane_id, bucket), message_id DESC)` | the comments, with the columns of `messages` plus `thread_root_id` and `parent_id` |
| `thread_buckets` | `((chat_id, lane_id), bucket DESC)` | the buckets of a lane |
| `chat_threads` | `(chat_id, root_id)` | the posts of a chat that have comments |
| `thread_lanes` | `((chat_id, root_id), lane_id)` | the lanes of a post's thread |

A **lane** is one list:
- the top-level comments of a post have `lane_id` = the post id;
- the replies under a top-level comment have `lane_id` = that comment's id.

`message_locations` of a comment also holds `lane_id` and `root_id`. A lookup by id tries `messages` first and, on
a miss, reads the location and then the lane, so every path that takes a message id (edit, delete, reactions,
reports, replies, media access, push, search) finds comments: 3 reads for a comment, 1 for a post as before.
`Page` takes `Lane` (0 is the timeline). Deleting a chat or clearing its history removes the lanes of the posts it
removes.

## Operations

- **Insert** writes the bucket and the location (in parallel) before the message, so
  every readable message is reachable; all writes are idempotent, so a failed insert is retried with the same
  ID. They carry the message's creation time as write timestamp (`USING TIMESTAMP`), so a delayed retry loses
  against every later edit, delete or chat deletion instead of bringing the message back. (This assumes the
  API instances' clocks are not ahead of the database nodes by more than the time between a send and the
  change; keep clocks synchronized.)
- **History** (`Page`): the newest page starts at the bucket of now plus one minute (IDs of other nodes or of a
  generator borrowing future milliseconds can be slightly ahead), so for an active chat 50 messages are one
  partition read. Older pages continue in the bucket of the `before` cursor and then in older buckets from
  `chat_buckets`; `after` walks the other way, `around` centres the window on the message and gives the room one side cannot use to the other. Messages hidden for
  the viewer are left out with one range query per partition read, and the page is filled up from further rows.
- **Edit and delete** are lightweight transactions (`IF deleted = false`, `IF EXISTS`), so they are serialized per
  message and an edit racing a delete for everyone can never bring the text back. A deleted message keeps its
  ID and place and shows as deleted; its content and attachment are cleared.
- **Remove** (a moderation decision) is a delete in the same lightweight transaction that also sets
  `removed_by_moderation` and the reason columns (migration `000004_moderation_removal`), see
  [moderation.md](moderation.md#removed-by-moderation).
- **Delete for me** inserts into `hidden_messages`; `Unhide` only clears `not_delivered`. Every write of a hidden
  row is a lightweight transaction, so `deleted_for_me` is final: a late `not_delivered` cannot replace it.
- **Reactions** of a page are read with one query (`message_id IN (...)`).
- **Unread counts** live in Redis ([redis.md](redis.md)); when they are missing, `CountAfter` recounts the messages
  after the read position that the user did not send, did not hide and that are not deleted (capped).
- **Read state** is `participants.last_read_message_id` in PostgreSQL. "Read by" for a message is the members
  whose position is at least the message ID (respecting the read-receipt privacy setting).
- **Sender profiles** of a page come from PostgreSQL in one query (`UserRepository.GetMany`).
- **DeleteChat** first removes the hidden markers, then works bucket by bucket in chunks of 500 messages: the
  reactions and locations of the chunk (32 statements in parallel), then a range delete of exactly the chunk's
  rows. An empty bucket's row in `chat_buckets` goes last. Each chunk has its own timeout and finished work is
  gone, so calling it again after a failure repeats at most one chunk. It is meant for the background worker,
  which runs it a second time after `DeleteGracePeriod` (2 minutes, longer than any request) to remove what
  requests that were in flight wrote afterwards (creation writes lose against the tombstones anyway; `Hide`
  writes its marker before and after the row, so the second pass finds it).
- **Locate** only reports messages whose row exists. A new location is written with a 7-day TTL and rewritten
  without one once the message is stored, so an insert that never completes leaves nothing behind for long.

## Consistency

Reads and writes use `SCYLLA_CONSISTENCY` (`local_quorum` by default), lightweight transactions `LOCAL_SERIAL`.
Every repository call runs under `SCYLLA_TIMEOUT` (5 s; a page that reads several partitions counts as one call).

## Keyspace and migrations

The keyspace is created outside the migrations because its replication differs per environment:

```sql
-- development (compose.dev.yaml creates it)
CREATE KEYSPACE messenger WITH replication = {'class': 'NetworkTopologyStrategy', 'datacenter1': 1};
-- production: three nodes per datacenter
CREATE KEYSPACE messenger WITH replication = {'class': 'NetworkTopologyStrategy', '<dc>': 3};
```

`make migrate-scylla` applies the migrations with golang-migrate (`x-multi-statement=true`: statements are split
on semicolons, so comments in the files must not contain one); `make migrate-scylla-down` rolls them back.

## Tests

The tests skip unless `TEST_SCYLLA_HOSTS` is set. They create a keyspace of their own, apply the migrations and
drop it afterwards. A local node for them:

```sh
docker run -d --name scylla -p 127.0.0.1:9042:9042 -p 127.0.0.1:19042:19042 scylladb/scylla:2026.1 \
  --smp 1 --memory 1G --overprovisioned 1 --developer-mode 1 --broadcast-rpc-address 127.0.0.1
TEST_SCYLLA_HOSTS=127.0.0.1:9042 go test ./internal/store/scylla/
```

`--broadcast-rpc-address 127.0.0.1` matters: the driver connects to the address the node advertises, which is
otherwise the container's internal one.

## Over HTTP

`internal/httpapi/message_server.go` serves the message use cases of `messages.Service` for clients without a
WebSocket, with the same rules as the WebSocket events:

- `GET /chats/{id}/messages` pages the history as the caller sees it (messages hidden for them are left out), oldest
  to newest, with at most one of `before`, `after` and `around` (an `around` message that is not in the chat is
  `404`). `next_cursor` continues in the direction of the request (older for the newest page, `before` and
  `around`; newer for `after`), `prev_cursor` the other way. A cursor is `null` when the store knows nothing is left
  in that direction; the way back (`prev_cursor` of a `before` or `after` page) is always set, and may lead to an
  empty page. Each message carries its reactions, and `read_by` holds the other members (direct chats and groups)
  whose read marker reached it, except its sender, if they share read receipts and did not block the caller. Only
  members whose marker reached the oldest message of the page are looked up.
- `POST /chats/{id}/messages` is the `message` event: `201` for a new message, `200` with the stored message when the
  `client_temp_id` was used before. It shares the rate limit of WebSocket sends.
- `PATCH /messages/{id}` (the sender's own text messages, not forwarded copies, which show someone else's words) and
  `DELETE /messages/{id}?scope=me|everyone` (everyone: the sender, and in groups owners, admins and moderators). A
  message the caller cannot see (hidden for them, deleted, in a chat they are not in) is `404`; deleting for oneself
  works on any message of one's chats.
- `POST /messages/{id}/forward` copies a message the caller can see into up to 20 chats they are in: same type, text
  and file (linked into the target chat, so its members can download it, also files from v1), with `forwarded_from`
  naming the original (the first original of a forwarded message). Every target is checked before anything is
  written. Each copy uses up one send of the sender's send budget. If a store fails midway, the answer is still `201`
  with the copies written so far, so a client never repeats copies that were delivered.
- `GET /chats/{id}/media?kind=image|visual|audio|file` lists messages with photos, photos and videos, audio and voice
  files, or other files (documents, archives), newest first,
  paged by message id (`attachment_links`, index from migration 000010, built concurrently). Messages deleted or
  hidden for the caller are skipped. One page looks at most at five times its size of links, so a chat full of
  hidden photos cannot make a request read the whole chat: the page then holds fewer items, and `next_cursor`
  continues where the scan stopped.
- `GET /chats/{id}/unsent` and `DELETE /chats/{id}/unsent/{client_temp_id}`: the caller's rejected sends of a chat
  (see below).

## Voice and video privacy

- In a direct chat, a `voice` message, or a `file` message with a video among its attachments, needs the recipient's
  `voice_video_messages` to let the sender in ([accounts.md](accounts.md#privacy)). Otherwise the send, a resend
  or a forward into that chat is refused with `403` `forbidden` and the field `voice_video_messages` (the WebSocket
  `error` event carries the same `field`). A refused send is kept as an unsent message like other `forbidden` sends;
  a forward stops before anything is written. Groups and Saved Messages are not affected.
- A forwarded copy keeps storing the original `sender_id`. When it is rendered (history, chat list, `message`
  events), `forwarded_from.sender_id` is `null` for every viewer whom the original sender's `forward_link` does not
  let in; `sender_name` stays, so clients show the name as plain text. The original sender always sees their own
  link.

## Day counts

The API counts sent messages per UTC day in PostgreSQL table `message_day_counts`, so the moderation service
can show messages per day without counting ScyllaDB rows. It has one row per day and message type:

| Column | Meaning |
| --- | --- |
| `day` | UTC date of the message id (the time the message was sent) |
| `type` | `text`, `file`, `voice`, `sticker`, `poll`, `contact` or `location` |
| `messages` | Messages of that type sent that day |
| `attachments` | Files in those messages; an album counts every file. Only `file` and `voice` have attachments |

- A message counts once when it is stored: a new send or a forward. A retried send with the same
  `client_temp_id`, a rejected send and system messages (group changes) are not counted. Edits and deletions do
  not change the count.
- Each API instance adds up its sends in memory and writes them every 10 seconds with one
  `INSERT … ON CONFLICT DO UPDATE SET messages = messages + …`, so any number of replicas add to the same rows
  without losing counts or locking each other on every message. A failed write is kept and tried again with the
  next one; on shutdown the instance writes what is left. A crashed instance loses at most its last 10 seconds.
- The rows hold totals only, never who sent what. They are kept forever (four rows a day). The moderation
  service reads the table with its read-only database user and copies the day into its own daily statistics.

## Rejected sends

A send that fails for a reason that may pass later is kept for the sender, so it survives a sign-out and shows on
all of their devices with its error and a retry: `forbidden` (privacy, a role), `blocked_by_user`, `rate_limited`
(WebSocket and HTTP sends) and `internal_error`. A send refused by the account status (`account_restricted`,
[moderation.md](moderation.md)) is not kept: it passes only after the status changes. Invalid sends and chats that are gone are not kept. The row
(`unsent_messages`, migration 000031) holds the request: type, text, reply, sticker, drawings, the poll, contact or
location (`payload`, migration 000058) and the ids of the
sender's own uploads, which the upload cleanup then leaves alone. Sending again with the same `client_temp_id`
deletes the row when it succeeds; the sender can also discard it. A user keeps at most 500, the oldest go first.

## Migration from v1 (cutover prerequisite)

The completed one-time migration copied v1 history into this store with its IDs, timestamps, reactions and visibility markers. Go now serves these reads. The importer is retired; see the [migration record](migration-v1.md) and [cutover outcome](switchover.md).

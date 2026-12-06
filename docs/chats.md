# Chats

The chat list, direct chats, groups, pins, read markers and approval requests: `internal/chats` (the use cases) and `internal/httpapi/chat_server.go`, `group_server.go` (the endpoints). Messages over REST are in [messages.md](messages.md).

## The chat list: `GET /chats`

One page of the caller's chats:
- **Order:** pinned chats first (most recently pinned first), then the others by their last activity (the newest message, or the creation of the chat), then by id.
- **Paging:** the cursor is opaque and names the last entry of the page. The list is a moving target: a chat that moves above the cursor while you page (a new message, a pin) is not in the later pages, and one that moves below it (unpinned) can show up twice. Clients page once after connecting and then follow the realtime events, which keep the list current.
- **Ordering data:** it comes from PostgreSQL alone. `chats.last_message_id` and `chats.last_activity_at` are written with every new message (migration 000009), so the order never needs the message store.
- **v1 chats:** chats from before migration 000009 order by their creation time and show no `last_message` until their next message. The completed one-time importer populated both columns from migrated history. That importer is retired; see [migration record](migration-v1.md).

Each entry carries:

- `name` and `avatar_url`: those of the peer as the caller sees them (their contact name for the peer, the peer's privacy settings), or the group's own.
- `peer` (direct chats) and `my_role` (groups; moderators show as `admin`, the contract has no moderators).
- `unread_count` from the Redis counters (`redis.Unread`), at most 999. When a user's counters are missing, a list request rebuilds them from ScyllaDB: `CountAfter` from each read marker, 16 chats at a time, one rebuild per user even for concurrent requests. A single chat (`GET /chats/{id}`, the events) counts only itself.
- `last_read_message_id`: the caller's read marker from PostgreSQL. `first_unread_message_id`: the oldest message after it that the counters count (not the caller's own, not system, not deleted), `null` when `unread_count` is 0. It comes from the same ScyllaDB pages as `last_message`; only a chat with more unread messages than those pages hold costs one more query (`UnreadIDs` with limit 1).
- `last_message`: the newest message the caller can see, read from ScyllaDB in parallel (16 at a time) for the chats of the page. In a direct chat whose last message the caller sent, `read_by` holds the peer once they read it, if they share read receipts and did not block the caller. A group's list entry carries no receipts.

`GET /chats/{id}` is one entry (`404` when the caller is not in the chat, `400` for an id that is not a number).

`folder` picks the list: `main` (the default), `requests` ([Requests folder](#requests-folder)) or `all` (both, one
order). Old clients that do not send it get only the main list. `archived` still filters inside the folder.

## Direct chats: `POST /chats`

`user_id` and an optional `initial_message`:

1. An existing chat of the pair is returned with `200`. If one of the two blocked the other, the answer is `403 blocked_by_user` instead.
2. Otherwise the other user's `direct_messages` setting decides:
   - `everyone` opens the chat;
   - `contacts` (`shared_chats` in the schema) opens it only when the requester is the other user's contact ([accounts.md](accounts.md#privacy)), otherwise `403`;
   - `nobody` refuses every new chat and every request (`403`); chats that exist stay;
   - `wait_approval` makes a request (`202` with the `ApprovalRequest`, the requester as they see themselves). Asking again returns the same pending request; asking after the chat was opened meanwhile returns the chat.

   An allow exception for the requester opens the chat whatever the setting, a deny exception refuses it. A block in either direction is `403`. Before the setting is asked, the requester's account status must allow a new chat with that user: `limited` and worse only with contacts and at most 5 new chats in 24 hours, `suspended` none (`403 account_restricted`, [moderation.md](moderation.md)). A new chat of a `limited` or worse requester always lands in the recipient's Requests folder.
3. A new chat is `201`. Both users get `chat_created` (before any message of the chat), and `initial_message` becomes its first message.
4. When the other user does not count the requester as a contact, the new chat lands in their [Requests folder](#requests-folder).

Everything that opens a direct chat or asks for one takes a lock on the pair (`pg_advisory_xact_lock` on the direct key), and opening a chat closes every pending request of the pair in either direction and sends their messages. So two users who ask each other end up with one chat that holds both messages, and an approval racing a new request leaves no stale request behind.

New chats and requests are rate limited (60 per hour, bursts of 20, per user).

`DELETE /chats/{id}` deletes a direct chat for both users, as v1 did:
- both get `chat_deleted`, their unread counters for it are dropped, and the membership cache forgets it;
- `chat.deleted` makes the worker delete the messages;
- the files of v1 attachments are deleted.

Groups are deleted or left with the group endpoints (`422` here).

## Pins and reading

- `PUT`/`DELETE /chats/{id}/pin`. At most 10 pinned chats per user, counting only chats the user is still in (`409`); pinning twice and unpinning an unpinned chat are fine. The caller's devices get `chat_list_update`. New messages and reads do not send `chat_list_update`: `message_new` and `read` carry what a client needs to reorder its list and update the counts.
- `POST /chats/{id}/read` with `message_id` moves the read marker forward (never back) and answers the unread count that is left. Read receipts go out as for the WebSocket `read` event, and `participants.last_read_at` is the `read_at` of the receipts.
- **Clearing the history:** `POST /chats/{id}/clear` with `scope` (`me` or `everyone`) and `up_to` (`newest`, the default, or `encryption`).
  - `scope: me` works for any member and moves only the caller's bound (`participants.cleared_before_message_id`). `scope: everyone` works for either member of a direct chat and for the owner and admins of a group; it moves the chat's bound (`chats.cleared_before_message_id`), removes pins and polls up to it, sends `history_cleared` to every member and deletes the messages for good (the worker's `chat-cleanup`; files are unlinked and gone after 24 h).
  - `up_to: newest` clears up to the newest message. `up_to: encryption` clears only the plain history from before the end-to-end encryption switch: the bound is the last message id below `encrypted_since`, derived from the time (Snowflake ids hold their time). The `encryption_enabled` line and everything after it stay. A chat that never switched answers `422 chat_not_encrypted`.
  - **Cleared by everyone (R1):** after a `scope: me` clear, the server takes the lowest bound over all members and the chat's own bound. When that floor rises above the chat's bound, the chat's bound moves up to it and the same physical clean-up runs (pins, polls, ScyllaDB rows, files, search documents) without a `history_cleared` event, since every member already stopped seeing those messages. It is one query over `participants` and applies to every chat.

## Requests folder

A direct chat that a stranger opens lands in the recipient's Requests folder instead of their main list
(`participants.is_request`, migration `000042_chat_requests`). Only the recipient's row is marked; the requester sees an
ordinary chat.

- **Stranger:** the recipient's `direct_messages` setting let the chat open (`everyone`), and the requester is not
  the recipient's contact: no `SharedChatViewers` match and no `direct_messages` allow exception. A chat that the
  recipient asked for themselves (their own pending request to the requester, closed by the opening) is never a
  request. Saved Messages, groups and chats opened by approving a `wait_approval` request are never requests.
  `wait_approval` stays the stricter option: nothing reaches the recipient until they approve.
- **Leaving the folder:** the recipient's first own message (sent or forwarded), `POST /chats/{id}/accept`, pinning or
  archiving the chat set `is_request = false`. Their devices get `chat_list_update` with `is_request: false`.
  Accepting twice changes nothing; someone else's chat is `404`.
- **Reading does not move it.** The recipient may read the messages (clients open request chats in preview mode and
  send no reads), and while the chat is a request its read marker does not make the requester a contact:
  `SharedChatPartners` / `SharedChatViewers` skip a direct chat whose protected user's row is a request.
- **Reads stay private:** while the chat is a request, the recipient's reads send no receipt to the requester (the
  `read` event goes only to the recipient's own devices) and their read marker is hidden from `read_by` in the
  requester's chat list and history. Accepting reveals the marker as it is then.
- **No push:** messages in a request chat queue no push notification for the recipient
  ([notifications.md](notifications.md)). The WebSocket `message` event still goes out, and unread counts work as
  usual, so clients can show a badge.
- `GET /chats?folder=requests` lists the folder (same order and paging as the main list) and
  `GET /chats/requests/count` answers `requests_count`, the number of request chats; a chat deleted for the
  recipient only counts again once a newer message arrives.

## Approval requests

- `GET /requests` is the caller's inbox of pending requests (direct messages and group invitations), newest first, paged by request id (a cursor that is not one of these is `400`). The requester is rendered as the caller sees them; `preview` is the message a direct-message request asked with, `group_name` the group of an invitation.
- `POST /requests/{id}/approve` on a group invitation adds the caller to the group (members get `group_updated`, the caller `group_created`); the answer is the group's chat entry.
- `POST /requests/{id}/approve` on a direct-message request opens the direct chat. Its first message is the request's message, sent by the requester. The answer is the chat as the caller sees it; both users get `chat_created`.
- `POST /requests/{id}/reject` turns the request down; the requester is not told.
- Answering a request twice is `409`, and someone else's request is `404`. The request is locked while it is answered, so two answers cannot both win.
- The recipient gets `approval_request_created` for a new request, and again when the requester attaches the first message to a pending request that had none.

## Groups

| Who | May |
|---|---|
| owner | everything an admin may, delete the group, transfer ownership |
| admin | change name, description and avatar; add and remove members (not the owner); make members admins or members again |
| member | read and write, leave |

In group messages, owners, admins and v1 moderators may also delete anyone's message for everyone. The contract knows `owner`, `admin` and `member`; v1 moderators show as `member`, since deleting messages is all they may do beyond a member.

- **Role checks:** every group change checks the actor's role under the group's row lock in the transaction that makes the change (`ChatRepository.*As`), so a role taken away a moment before cannot still be used. Changes are rate limited per user (60 per minute, bursts of 30).
- **Members:** `POST /groups` (at most 200 members at once) and `POST /groups/{id}/participants` follow each invitee's `group_invites` setting, as v1 did:
  - an allow exception lets the caller add them;
  - otherwise `wait_approval` makes an invitation that waits in the invitee's inbox (the group lists them once they accept);
  - a deny exception refuses;
  - then `everyone`, `contacts` (`shared_chats` in the schema: the invitee counts the caller as a contact) and `nobody` decide; new users start with `contacts`;
  - a block refuses.

  A member who refuses invitations fails group creation (`403`) or the add (`403`). Adding a member twice is `409`. An outsider gets `404` for everything, before any setting of the invitee is looked at.
- **Invitations:** accepting one adds the user only while whoever invited them may still add members (`409` otherwise). Joining, by an invitation or by being added, settles every other pending invitation of the user to that group.
- **Taking part:** a member who was added by someone else does not count the group's members as contacts until they read or write in it; creating the group or accepting an invitation counts at once (`participants.engaged`, see [accounts.md](accounts.md#privacy)).
- **Leaving and removing:** `POST /groups/{id}/leave` and `DELETE /groups/{id}/participants/{user_id}` remove the member and their pin of the group. The removed member gets `chat_deleted` and no further events of the group, and their unread counter for it is dropped. The owner cannot leave (`409`) or be removed (`403`) and has to transfer ownership first (`POST /groups/{id}/transfer-owner`; the old owner becomes an admin). When the membership cache cannot be cleared after a few quick retries, the removal stays done in PostgreSQL but the answer is `503`, so a client does not report a removal while the cached membership may still let the member in; retrying clears the cache. Deleting a chat or group answers the same way.
- **Avatar:** `PUT /groups/{id}/avatar` takes an image the caller uploaded with purpose `avatar`. The group's members may download it through `/attachments/{id}/content`.
- **Deleting:** `DELETE /groups/{id}` (the owner) deletes the group for everyone. Members get `chat_deleted`, and the worker deletes the messages.
- **Events:** after a change the members get `group_updated` with the group as each of them sees it, and added members get `group_created`. They are sent in the background, so they can arrive before or after the HTTP answer:
  - Changes that come while a group is being rendered are folded into one more run with the latest state. The runs of one group never overlap, so nobody gets an older state after a newer one.
  - At most 4 groups render at once.
  - Groups of more than 100 members send their events with an empty `members` list; clients load the members with `GET /groups/{id}`. Every member sees the list rendered for them, so the cost grows with the square of the size.
- **Size:** a group has at most 10,000 members. Adding a member, accepting an invitation and joining by link or public name check it under the group's row lock and answer `409` `limit_reached` when the group is full.

## Channels

A channel is a group with `group_mode = channel`, created with `POST /groups` and `"mode": "channel"`. The mode cannot change later. Everything about groups above applies, with these differences:

| Who | May |
|---|---|
| owner, admin | post, forward into the channel, edit their posts, pin for everyone, `@all`, see and page the subscribers, read the role log and poll voters |
| moderator | what a subscriber may, and delete posts |
| member (subscriber) | read, react, vote in polls, pin for themself, leave |

- **Posting:** every path that writes a message (send, forward, edit, resend) checks the sender's role. A subscriber gets `403` `forbidden`, and the refused send is not kept as unsent.
- **Subscribers are strangers to each other:** channels count for none of the "shares a chat" checks (`SharedChatPartners`, `SharedChatViewers`, `calls_from = shared_chats`, common groups), and presence and `user_updated` do not fan out through a channel. Reading a channel sends no read receipt to anyone, history pages carry no `read_by`, and typing indicators are dropped.
- **Members:** `GET /groups/{id}` and the group events always have an empty `members` list and carry `member_count`. Only the owner and admins page through the subscribers (`GET /groups/{id}/participants`); everyone else gets `403`.
- **Joining and leaving** write no system line, so they do not move the channel up in anyone's chat list. `group_updated` for such a change goes only to the owner, the admins and the user who joined; a change of name, avatar or roles still goes to everyone.
- **Calls:** `POST /chats/{id}/call` answers `403` `calls_not_allowed`.
- **Not end-to-end encrypted**, also when private.
- **One render per post:** a new post or system line is rendered once, with the author as a stranger sees them (no contact names, no per-viewer privacy exceptions), and the same bytes go only to subscribers who are online now. The author's own devices get their copy with `client_temp_id`. Offline subscribers catch up through history. With 10,000 subscribers and 10 % online, one post costs 54 ms and 0.9 MB in the API instead of 293 ms and 48 MB (`BenchmarkChannelPostTo10000Subscribers`, 29 Nov, on a developer PC).
- **Unread:** a channel keeps no unread counter per subscriber. `unread_count` is counted from the message store when the chat list or the chat is read (cost grows with the unread posts, not with the subscribers), and reading writes no counter.
- **`@all`** is plain text in a channel: no mention rows and no `@` badge. Every post already notifies every subscriber who did not mute the channel. A personal `@username` still counts as a mention.
- **Pushes** show the channel's name and avatar, never the admin who posted.
- **Views:** a post's `view_count` counts the subscribers who read up to it at least once. It moves with the read marker: when a subscriber's marker moves forward, every post between the old and the new marker gains one view (at most 200 per read; the subscriber's first read counts only the post it reads; the author's own reads never count). Stored in `channel_post_views`.
- **Reactions:** counts only. Channel reactions live in PostgreSQL (`channel_reactions`, one row per user and emoji), and triggers keep `channel_reaction_counts` in step, also when an account is deleted. A message carries `reaction_counts` and, in `reactions`, only the caller's own reactions; nobody, the owner included, sees who reacted. `reaction_add` / `reaction_remove` go only to the reacting user's own sessions.
- **`post_stats`:** view and reaction changes are merged per post and sent at most every 10 s (`realtime.PostStatsEvery`) to the subscribers who are online, the same frame for all of them. An edited post is also rendered once, with its counts, for the online subscribers.
- **Not yet built** (later milestones of the channels plan): poll votes still go to every member as they happen, and channel tags.

### Category and tags

A public channel has one category from a fixed list and up to 5 tags (C11).
- **Setting them:** `PATCH /groups/{id}` with `category` (one of the 16 values of `ChannelCategory`, or `null`) and `tags` (replaces all tags). Owner and admins only. A channel without a public name gets `422`; clearing them always works.
- **Cleaning:** a leading `#`, spaces and punctuation are dropped and letters are lowercased (`#Game Dev` → `gamedev`); a tag keeps 1 to 24 letters or digits of any script; duplicates collapse.
- **Blocklist:** `channel_tag_blocklist`, kept by staff through the internal API ([internal-api.md](internal-api.md)). A blocked tag cannot be set (`422`), and blocking a tag removes it from every channel that has it.
- **Search:** `GET /public-groups` matches `q` against the start of a tag too, and filters by `category` and `tag` (GIN index on `chats.tags`). Tapping a tag on a card uses `tag`.
- Private channels have no category or tags.

### Signed posts

`sign_posts` (owner and admins, `PATCH /groups/{id}`; default off) decides how a channel post shows its author (C4):
- **Off:** the post is shown as the channel. `sender` is `null` for everyone except the post's own author (history, chat list, live events, edits). A post forwarded elsewhere names the channel, without a link to the author.
- **On:** `sender` is set and `signature` carries the author's display name. A forwarded post names "channel · author".
- The server always keeps the real sender, so reports and moderation see who posted. Comments always show their sender.
- **Frontend 0.6.40** (production until the channels frontend ships) renders a `null` sender as "System" without an avatar and does not crash; it cannot create channels.

### Sensitive and recommendable

Two channel settings, changed only by the owner (`PATCH /groups/{id}`; `403` for admins), for every channel:
- `sensitive` (default off): the channel is 18+. `Group` and the public card carry it, so apps label it. Staff can mark a channel 18+ too (`sensitive_by_staff`, see below); the owner cannot undo that.
- `recommendable` (default on): whether the channel may be recommended to people who do not follow it. Nothing recommends channels yet; the coming "For you" feed reads it.

### Staff actions

The moderation team acts on whole channels through the internal API ([internal-api.md](internal-api.md#staff-actions-on-channels)):
- **Remove the public name:** the name is cleared and `public_name_locked` is set; the owner cannot set a new one until staff allow it again.
- **Suspend:** `suspended` on `Group`. Members still read; posts, edits and comments are refused (`403`); the public card, invite links, search, the preview and joining all answer as if the channel did not exist.
- **Mark 18+:** `sensitive_by_staff` on `Group`; the public card's `sensitive` covers both flags.
- **Remove topics:** the category and/or some tags; blocking a tag for every channel stays the tag blocklist.

### Who may see a sensitive channel

`audience.Gate.MaySee` (`internal/audience`) decides whether a viewer who is not a member may see a sensitive channel. The public card, search and Discover (`GET /public-groups`) and the preview call it; members always see their channels. Today it lets everyone see them. The feed fills it in from the birth year (decision A1: under 18 or no birth year never see sensitive channels), without touching the routes.

### Read before subscribing

A signed-in user can read a channel with a public name before following it (C6):
- `GET /public-groups/{public_name}/posts` returns the newest 50 posts (no comments, both cursors `null`). Older posts need a subscription. It works for members too and shares the per-user lookup rate limit with `GET /public-groups/{public_name}`.
- Readers see posts the way a subscriber who did not write them does: unsigned posts have `sender: null`, and the counts of reactions, views and comments are shown. Reading counts no views and marks nothing read.
- The files of the posts open for readers (`GET /attachments/{id}/content`), and readers can report a post with `POST /chats/{chat_id}/messages/{message_id}/report`. Comments stay closed to them.
- A user banned from the channel, a group that is not a channel, and a channel without a public name answer `404`.

### Comments

Every channel post has a comment thread inside the channel, two levels deep: top-level comments, and replies under
each of them.
- **Writing:** `POST /chats/{id}/messages` (or the WebSocket `message` event) with `thread_root_id` = the post.
  - With `reply_to` = a top-level comment, the comment is a reply under it.
  - With `reply_to` = a reply, it is a reply under the same top-level comment and quotes the reply.
  - Every subscriber may comment, edit and delete their own comments, and react (counts only).
  - Owner, admins and moderators delete any comment.
  - Polls cannot be comments.
- **Reading:** `GET /chats/{id}/messages/{post}/comments` pages the top-level comments; `GET /chats/{id}/messages/{comment}/comments` pages the replies of a top-level comment. Commenters are shown by name and avatar, but commenting creates no contact, presence or read-receipt link.
- **Out of the timeline:** comments never show in the channel's history, unread count, chat order, media and link lists, or pins (`422` for a comment). A read marker cannot point at a comment (`422`).
- **Counts:** a post's `comment_count` counts all its comments and replies; a top-level comment's counts its replies (`channel_comment_counts`). Deleting a comment for everyone lowers both.
- **Controls:**
  - `PATCH /groups/{id}` with `comments_enabled` and `comment_slow_mode` (0, 10, 30, 60, 300, 900 or 3600 seconds; owner, admins and moderators are exempt). A comment within the slow mode is `429`.
  - `PUT /chats/{id}/messages/{post}/comments-enabled` turns one post's comments on or off. A comment where comments are off is `403`.
  - `PUT`/`DELETE /groups/{id}/comment-bans/{user_id}` (owner, admins, moderators) stops a subscriber from commenting; they keep reading.
- **Live:**
  - the app sends `thread_open` with the post id while the thread is on screen (again at least every 2 minutes) and `thread_close` when it leaves;
  - new, edited and deleted comments go only to those users (a Redis sorted set per post, entries expire after 2 minutes) and to the author;
  - comment counts reach everyone through `post_stats`, merged every 10 s.
- **Pushes:**
  - go to the author of the comment that was answered and to `@mentioned` subscribers;
  - post authors who opted in with `PUT /groups/{id}/comment-notifications` also get one for every comment on their posts;
  - there is never a push to all subscribers.

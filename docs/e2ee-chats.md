# Encrypted direct chats

Milestone 2 of end-to-end encryption: a direct chat can switch to Megolm, after which the server stores and delivers envelopes it cannot read. The key server of milestone 1 (`docs/e2ee-keys.md`) carries the keys; this page covers the chat side. Encrypted groups (milestone 4) follow the same message rules; their switch, member limits and history requests are in [e2ee-groups.md](e2ee-groups.md). Milestone 2 runs on development and staging only (`E2EE_SERVER_NAME` set); production stays without it until it is decided.

## Matrix names

| Matrix name | Here |
|---|---|
| room id | `!<chat id>:<E2EE_SERVER_NAME>` |
| `device_id` of an envelope | the sending session UUID |

## The switch

`POST /chats/{chat_id}/encryption` (`encryptChat`) switches a direct chat once. Either member may call it.

| Situation | Answer |
|---|---|
| the server has no `E2EE_SERVER_NAME` | `501` |
| not a member | `404 not_found` |
| a channel | `409 conflict` (groups: [e2ee-groups.md](e2ee-groups.md#switching-an-existing-group)) |
| a member has no master cross-signing key or no current key backup version | `409 e2ee_not_ready` |
| onboarding is stopped (`E2EE_ONBOARDING=stopped`, [below](#emergency-stop)) | `403 e2ee_onboarding_closed` |
| ready | `200`, the chat with `encrypted_since` |
| already switched | `200`, the chat unchanged, nothing sent again |

The switch is one-way for a direct chat and is stored as `chats.encrypted_since` (a check constraint allows it only on direct chats and groups that are not channels). On the switch the server writes a system line `encryption_enabled` and sends `chat_list_update` to both members. Existing direct chats switch the same way once both members finished setup.

### Old history

The plain messages from before the switch stay readable to the server. `POST /chats/{chat_id}/clear` with `up_to: encryption` removes them and keeps the `encryption_enabled` line and everything after it ([chats.md](chats.md#pins-and-reading), same roles as any clear). With `scope: everyone` they are deleted for good; with `scope: me` they are deleted once every member cleared them.

### Search

The shared switch (direct chats and groups) emits the internal event `chat.encryption_enabled`. The search indexer removes the chat's documents on it and once more after the grace period, and a one-time backfill at worker start removes those of chats that switched earlier ([search.md](search.md#keeping-it-current)). Encrypted messages were never indexed.

## New chats, Saved Messages and requests

Since contract 2.1.0-alpha.77 (milestone 5, decisions S3 and SM1) a direct chat between two people who both finished
setup starts encrypted: `POST /chats` sets `encrypted_since` when it creates the chat, and there is no
`encryption_enabled` line. "Saved Messages" (the caller's own id) starts encrypted when the caller finished setup;
readiness counts that one member once, and the switch above also accepts such a chat. If either person has no setup,
the chat starts plain as before and can be switched later.

| First message on `POST /chats` | Both set up | Either not set up |
|---|---|---|
| `initial_message` (plain) | `409 chat_encrypted` | as before |
| `initial_encrypted` (envelope + franking commitment) | sent as the creator's first message, stamped as on send | `409 chat_not_encrypted` |
| both | `422` | `422` |

A request (`direct_messages: wait_approval`) between two set-up people reserves the chat id at once
(`approval_requests.reserved_chat_id`, from the chat id sequence) and returns it as `ApprovalRequest.chat_id`, so the
requester's client can encrypt for room `!<chat id>:<E2EE_SERVER_NAME>` before the chat exists. The envelope and its
commitment are stored in `approval_requests.envelope` and shown to the recipient as `preview_encrypted` and
`preview_franking.commitment` (`GET /requests`, WebSocket `approval_request_created`). The commitment lets the
recipient's client check the text and franking key it would report; the server stamp comes only when the request is
approved and the envelope becomes a message.

A pair has at most one pending request. Asking again (`POST /chats` for the same person) reuses it and
fills only fields that are still empty (`message_text`, `envelope`, `reserved_chat_id`), so a request made without a
first message can get its envelope later, once, and only from the requester. The report copy of a request uses the
request's `created_at` as `sent_at`, also when the envelope came later.

| Event | What happens to the envelope |
|---|---|
| approval | the chat is created under the reserved id, encrypted from the start; the envelope becomes the requester's first message (stamped as on send) and is deleted from the request in the same transaction |
| the recipient opens the chat with `POST /chats` instead | same as approval (the pending requests of the pair are closed) |
| rejection | deleted when the request is answered |
| account deletion | the request rows go with the account (`ON DELETE CASCADE`) |

Requests do not expire today. A pending plain request of the pair (made before both people finished setup) keeps
the pair plain until it is answered: the chat it opens starts plain and delivers its text, so `initial_encrypted`
answers `409 chat_not_encrypted` and a plain `initial_message` is accepted. The server decides this before it writes
anything and checks it again under the pair's lock, so a first message is either stored or refused, never dropped.
When the pair already has a chat, `POST /chats` returns it (`200`) and sends neither first-message field.

## Messages

After the switch the chat takes only encrypted messages: `text`, and from milestone 3 `file` and `voice` messages
with encrypted uploads ([e2ee-media.md](e2ee-media.md)):

- `SendMessageRequest.encrypted` (HTTP) or `data.encrypted` of the WebSocket `message` event carries an `E2EEEnvelope`: `algorithm` (`m.megolm.v1.aes-sha2`), `ciphertext` (unpadded base64, at most 24576 characters), `session_id`, `sender_key` (1 to 128 printable ASCII characters each) and `device_id`, which must be the sending session.
- An encrypted message has no `content`, drawings, poll, contact or location, takes only encrypted uploads, and is not a comment. `reply_to` works as usual. A `sticker` message carries nothing but the envelope: see [Stickers](#stickers). A `poll` message is a sealed poll with the cleartext `sealed_poll` next to the envelope ([message-types.md](message-types.md#sealed-polls-encrypted-chats)).
- The server keeps the cleartext metadata it needs: type, reply-to, mentions and the `@all` flag, edit and delete markers. `mentions` (at most 50 unique ids) and `mentions_all` are sent next to the envelope because the server cannot read the text. Only members count, the sender never; `mentions_all` counts only in groups and only for owners and admins, as `@all` in text does.
- The envelope is stored as JSON in the ScyllaDB column `envelope` of `messages` and `thread_messages`; `content` stays `null`. `Message.encrypted` and the deprecated `ReplyPreview.encrypted` carry it to clients in history, chat-list previews and events. See [Previews](#previews) for the size cap.

Refusals, all `409`:

| Request | Code |
|---|---|
| a plain send, plain edit, forward into or out of the chat, or an import into the chat | `chat_encrypted` |
| an envelope to a chat that did not switch, or an envelope edit of a plain message | `chat_not_encrypted` |

Over WebSocket the same refusals arrive as `error` events with these codes.

## Reactions

A reaction in an encrypted chat is an envelope too: a Megolm event with the emoji inside, franked like a message. The target message id stays cleartext.

- WebSocket `reaction_add` takes `data.encrypted` (and an optional `franking_commitment`) instead of `emoji`. The ack carries `{"reaction_id": "…"}`.
- WebSocket `reaction_remove` takes `data.reaction_id` instead of `emoji` and removes only the caller's own row; anything else answers `not_found`.
- A plain `emoji` add in an encrypted chat answers `chat_encrypted`; an envelope in a plain chat answers `chat_not_encrypted`. Removing an old plain reaction from before the switch still works.
- At most 20 reactions per user per message; the 21st answers `limit_reached`. The server inserts the row, then reads the user's first 20 reaction ids on the message; when the new id is not among them it removes its own row and refuses. Ids grow with time, so the earliest 20 win and racing adds never all lose; an add whose id was drawn earlier but written later can leave a user a few rows over 20, at most one per request still in flight.
- Storage: ScyllaDB `message_reaction_envelopes ((chat_id, message_id), user_id, reaction_id)` (migration 000010) with the stamped envelope. One row per reaction, so concurrent reactions never overwrite each other. Deleting for everyone, removal by moderation, clearing the history and deleting the chat remove the rows.
- History pages carry up to 50 envelopes per message in `Message.encrypted_reactions` and the full count in `reaction_total`. `GET /chats/{chat_id}/messages/{message_id}/reactions?after=` pages the rest (members who can see the message only; `limit` up to 100).
- Events: `reaction_add` carries `encrypted_reaction`; `reaction_remove` carries `reaction_id` and `user_id`. Reactions never send a push.

## Stickers

A `sticker` message in an encrypted chat is `type: sticker` with the envelope and `franking_commitment`, and nothing else: no `sticker_id`, no attachment, no `content`. The server does not learn which sticker was sent. Since contract 2.1.0-alpha.88:

- A cleartext `sticker_id` next to `encrypted` answers `422`, so no client can leak it. This holds for sends, app forwards (`forwarded_from`) and encrypted imports, where a `sticker` is now allowed with the envelope only. Sticker messages cannot be edited, so edits carry no sticker either.
- Inside the envelope the app puts `pack_id`, `pack_slug` (missing for built-in packs), `sticker_id` and `emoji`; the sender commits to that content like any other non-text content ([Franking](#franking-reports)).
- Receivers load the whole pack with `GET /stickers/packs/{pack_id}?slug={pack_slug}`. With the matching slug any signed-in user gets the pack and every live sticker image, also after the owner deleted the pack or the account (`is_deleted: true`). It does not count as opening the share link: the pack cannot be added or sent from that way. Built-in packs need no slug.
  - The slug is the pack's share token: 12 characters from a cryptographic random source, made by the server and never chosen by a person. So `pack_id` plus `slug` cannot be guessed, while pack ids alone are sequential.
  - The server compares the slug in constant time. A wrong slug answers `404`, like an unknown pack.
- When the pack is unavailable (`404`: wrong slug, or hidden after reports) or the sticker is no longer in it, the app shows the emoji from the envelope.
- History, previews, search hits and events never carry `sticker` or `attachment` for an encrypted sticker message. Rows stored before alpha.88 (staging only; E2EE is not on in production) still hold `sticker_id` and the image id in ScyllaDB, but reading a message drops both, so they are never shown.
- Recent stickers: encrypted sends do not touch `GET /stickers/recent`, because the server must not learn the sticker. A separate call to record a recent sticker would tell the server the same thing. The app keeps recent stickers from encrypted chats on the device; syncing them across devices is on the later list (L158).
- Stickers are sent over HTTP only, like plain stickers: the WebSocket `message` event takes no stickers.

## Forwards by the app

`POST /messages/{id}/forward` keeps answering `chat_encrypted` for encrypted sources and targets: the server cannot copy an envelope it cannot read. Instead the app decrypts the source and sends a new envelope to each target:

- The send carries `forwarded_from {chat_id, message_id}` next to `encrypted` (HTTP or WebSocket). Without an envelope it is refused with `422`.
- The server checks that the sender can see the source message (`404` otherwise; system and deleted messages answer `422`) and stores "Forwarded from" with the same rule as server forwards: the original sender, or the channel name for channel posts (`forward_link`).
- The send may list attachments that belong to the visible source message, even when someone else uploaded them; they must be encrypted uploads. Any other attachment must still be the sender's own unused upload.
- Each copy is one send: it counts once against the send rate limit.

## Previews

- `ReplyPreview.encrypted` still carries the quoted envelope but is deprecated since alpha.75 and will be removed (L15): the client should find the quoted message by `id` in its own history and decrypt it there.
- The chat list's `last_message.encrypted` is set only when the stored envelope is at most 3 KiB. A bigger one leaves `encrypted` and `franking` `null` and sets `encrypted_truncated: true`; the client loads the message itself.

## Races with the switch

A plain send checks `encrypted_since` before the write and again right after it. When the chat switched in between, the server deletes the message for everyone before any delivery, event or push, releases the `client_temp_id` and answers `chat_encrypted`; the client then sends it again as an envelope. This is a re-check after the write, not one transaction with the switch, so the deleted message leaves a tombstone in history. The delete also removes the message's link and file index rows, as a delete for everyone does.

The other plain writes follow the same rule:

- **Forwards** (`POST …/forward`) re-check every copy after writing it; a copy into a chat that switched is deleted the same way and the call answers `chat_encrypted`.
- **Plain edits** re-check after the write; when the chat switched, the server writes the previous text back (the message keeps an `edited_at`) and answers `chat_encrypted`, so text typed after the switch is never stored.
- **Plain imports** keep their messages hidden until `finish`; `finish` checks the chat again and answers `chat_encrypted` when it switched, so the plain history never becomes visible.
- **Kept unsent sends** are saved only while the chat row, locked for the save, is still plain, and both switches (direct chats and groups) delete the kept sends of the chat in their transaction.

## Edits and deletes

An edit of an encrypted message sends a new envelope (`EditMessageRequest.encrypted` or `data.encrypted` of the WebSocket `edit` event) with new `mentions` and `mentions_all`. The server replaces the stored envelope in place and sets `edited_at`, as it replaces `content` for plain text: one envelope per message id. Only the sender may edit, from the session named in `device_id`. Messages from before the switch stay readable but can no longer be edited.

Deleting for everyone, and removal by moderation, clear the envelope with the content.

## Franking (reports)

The server cannot read an encrypted message, so a report proves its text with message franking:

1. The sender draws a 32-byte franking key for each message (and each edit), puts it inside the ciphertext, and
   sends `franking_commitment = HMAC-SHA-256(franking key, text)` as unpadded base64 next to the envelope.
2. On accept the server stamps it: `tag = HMAC-SHA-256(server key, commitment || chat id || sender id || message id
   || time)`, the ids as 8-byte big-endian integers and the time as Unix milliseconds (8 bytes). The time is the
   message's creation time, or the edit time for an edit. The stamp (`commitment`, `tag`, `key_id`, time) is stored
   with the envelope; `Message.franking` shows `commitment`, `tag` and `key_id` to the recipients.
3. A report (`POST /chats/{chat_id}/messages/{message_id}/report`) sends `franked`: the text and franking key of
   the reported message and of up to 5 messages before and after it that the reporter decrypted. For each the
   server checks that the message is in the report, that its stored tag is valid for this chat, sender, message and
   time, and that `HMAC-SHA-256(franking key, text)` equals the commitment. A message whose decrypted content is
   not plain `m.text` (a file, voice message, poll, sticker, location, contact or import header) sends `content`
   instead of `text`: the sender committed to its Matrix canonical JSON, so the server checks that, and keeps its
   `body` as the text (files: [e2ee-media.md](e2ee-media.md#reported-files)). Any failure answers `422` (field `franked`),
   so nothing unverified is saved.
4. The report copy marks encrypted messages with `encrypted: true`; checked ones carry their text and
   `verified: true`. messenger-moderation shows them as verified content; an encrypted message without checked
   text shows no text.
5. A pending encrypted request has no message yet: its envelope and commitment wait in `approval_requests.envelope`.
   The recipient reports it with `POST /requests/{request_id}/report` and `franked` = `{text, franking_key}` (the
   first message of a request is always text). The server checks `HMAC-SHA-256(franking key, text)` against the
   commitment stored with the request and saves the text in the report copy, so a later rejection, which deletes
   the envelope, keeps the evidence. There is no server tag on a request: the row is the evidence. The server writes
   it in the transaction that creates the request, from the requester's authenticated call, and nothing changes it
   until the request is answered; a tag would only guard against someone who can write to the database, and they
   could change the report itself as well. Requests made before this feature stay reportable with text. After
   approval the message is stamped on send like any other and reported with the message report.

The server key comes from `E2EE_FRANKING_KEY` (`<key id>:<base64 key>`, at least 32 bytes). To rotate, set a new
key with a new id and move the old one to `E2EE_FRANKING_OLD_KEYS`, so stamps made with it still verify. Without a
key the server stamps nothing: sending still works, but such messages cannot be reported with verified text. So
with `APP_ENV=production` and `E2EE_SERVER_NAME` set, the API and `deploy/go/deploy.sh` refuse to start without
`E2EE_FRANKING_KEY`; development and test start without it.

`franking_commitment` is required (`422` without it) on every encrypted send, edit, reaction, imported message and
encrypted request (L26). Messages and reactions stored before the rule keep no stamp and stay not reportable with
text.

The plaintext the commitment covers is the decrypted text exactly as the sender's client sent it (the `body` of the
Megolm event). For `file` and `voice` messages it is the canonical JSON of the whole content, and the report sends
`content` instead of `text` ([e2ee-media.md](e2ee-media.md#reported-files)).

## Emergency stop

`E2EE_ONBOARDING` (`open`, the default, or `stopped`; it only matters while `E2EE_SERVER_NAME` is set) lets the
operator stop new end-to-end encryption without a deploy of the clients. While stopped:

- the first cross-signing upload (`POST /e2ee/keys/device-signing/upload` for a user with no master key), the
  switch of a direct chat or a group, and `POST /groups` with `encrypted` answer `403 e2ee_onboarding_closed`;
- new direct chats, Saved Messages and requests start plain;
- `GET /me` shows `e2ee_onboarding: stopped`, so the apps hide the setup offer.

Nothing for users who already set up is blocked: their key uploads, backups, to-device messages, encrypted sends,
imports, and requests that already reserved an encrypted chat keep working. The API logs a warning at start while
it is stopped.

## Server name pin

`E2EE_SERVER_NAME` is part of every Matrix user id inside every signed key. At start the API reads one stored device
key and refuses to start when the server part of its `user_id` differs from `E2EE_SERVER_NAME`; the error names both
values. With no stored keys it starts. With `E2EE_SERVER_NAME` empty the check does not run (the key server is off).
`E2EE_FRANKING_KEY` or `E2EE_ONBOARDING` set while `E2EE_SERVER_NAME` is empty gives a warning at start (L27).

## What the server skips

The server cannot read an envelope, so for encrypted messages it skips:

- the search index (`search.indexable` leaves out messages with an envelope),
- the link index (`chat_links`) and link previews,
- mention parsing of text (the client sends `mentions` instead),
- pin snippets in the `message_pinned` system line,
- push text: the push carries `encrypted: true` and, for the web, the envelope when it fits
  ([notifications.md](notifications.md)),
- the unsent queue: a refused or rate-limited envelope is not kept for a retry, and neither is a plain send to an encrypted chat (HTTP and WebSocket), so no plaintext is stored for a chat that switched.

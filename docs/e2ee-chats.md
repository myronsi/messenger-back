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
| ready | `200`, the chat with `encrypted_since` |
| already switched | `200`, the chat unchanged, nothing sent again |

The switch is one-way for a direct chat and is stored as `chats.encrypted_since` (a check constraint allows it only on direct chats and groups that are not channels). On the switch the server writes a system line `encryption_enabled` and sends `chat_list_update` to both members. Existing direct chats switch the same way once both members finished setup.

## Messages

After the switch the chat takes only encrypted messages: `text`, and from milestone 3 `file` and `voice` messages
with encrypted uploads ([e2ee-media.md](e2ee-media.md)):

- `SendMessageRequest.encrypted` (HTTP) or `data.encrypted` of the WebSocket `message` event carries an `E2EEEnvelope`: `algorithm` (`m.megolm.v1.aes-sha2`), `ciphertext` (unpadded base64, at most 24576 characters), `session_id`, `sender_key` (1 to 128 printable ASCII characters each) and `device_id`, which must be the sending session.
- An encrypted message has no `content`, sticker, drawings, poll, contact or location, takes only encrypted uploads, and is not a comment. `reply_to` works as usual.
- The server keeps the cleartext metadata it needs: type, reply-to, mentions and the `@all` flag, edit and delete markers. `mentions` (at most 50 unique ids) and `mentions_all` are sent next to the envelope because the server cannot read the text. Only members count, the sender never; `mentions_all` counts only in groups and only for owners and admins, as `@all` in text does.
- The envelope is stored as JSON in the ScyllaDB column `envelope` of `messages` and `thread_messages`; `content` stays `null`. `Message.encrypted` and `ReplyPreview.encrypted` carry it to clients, in history, chat-list previews and events.

Refusals, all `409`:

| Request | Code |
|---|---|
| a plain send, plain edit, forward into or out of the chat, or an import into the chat | `chat_encrypted` |
| an envelope to a chat that did not switch, or an envelope edit of a plain message | `chat_not_encrypted` |

Over WebSocket the same refusals arrive as `error` events with these codes.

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
   time, and that `HMAC-SHA-256(franking key, text)` equals the commitment. Any failure answers `422` (field
   `franked`), so nothing unverified is saved.
4. The report copy marks encrypted messages with `encrypted: true`; checked ones carry their text and
   `verified: true`. messenger-moderation shows them as verified content; an encrypted message without checked
   text shows no text.

The server key comes from `E2EE_FRANKING_KEY` (`<key id>:<base64 key>`, at least 32 bytes). To rotate, set a new
key with a new id and move the old one to `E2EE_FRANKING_OLD_KEYS`, so stamps made with it still verify. Without a
key the server stamps nothing: sending still works, but such messages cannot be reported with verified text. A
message sent without `franking_commitment` cannot either.

The plaintext the commitment covers is the decrypted text exactly as the sender's client sent it (the `body` of the
Megolm event). For `file` and `voice` messages it is the canonical JSON of the whole content, and the report sends
`content` instead of `text` ([e2ee-media.md](e2ee-media.md#reported-files)).

## What the server skips

The server cannot read an envelope, so for encrypted messages it skips:

- the search index (`search.indexable` leaves out messages with an envelope),
- the link index (`chat_links`) and link previews,
- mention parsing of text (the client sends `mentions` instead),
- pin snippets in the `message_pinned` system line,
- push text: the push carries `encrypted: true` and, for the web, the envelope when it fits
  ([notifications.md](notifications.md)),
- the unsent queue: a refused or rate-limited envelope is not kept for a retry.

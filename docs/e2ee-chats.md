# Encrypted direct chats

Milestone 2 of end-to-end encryption: a direct chat can switch to Megolm, after which the server stores and delivers envelopes it cannot read. The key server of milestone 1 (`docs/e2ee-keys.md`) carries the keys; this page covers the chat side. Milestone 2 runs on development and staging only (`E2EE_SERVER_NAME` set); production stays without it until it is decided.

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
| a group or channel | `409 conflict` |
| a member has no master cross-signing key or no current key backup version | `409 e2ee_not_ready` |
| ready | `200`, the chat with `encrypted_since` |
| already switched | `200`, the chat unchanged, nothing sent again |

The switch is one-way and is stored as `chats.encrypted_since` (a check constraint allows it only on direct chats). On the switch the server writes a system line `encryption_enabled` and sends `chat_list_update` to both members. Existing direct chats switch the same way once both members finished setup.

## Messages

After the switch the chat takes only encrypted `text` messages:

- `SendMessageRequest.encrypted` (HTTP) or `data.encrypted` of the WebSocket `message` event carries an `E2EEEnvelope`: `algorithm` (`m.megolm.v1.aes-sha2`), `ciphertext` (unpadded base64, at most 24576 characters), `session_id`, `sender_key` (1 to 128 printable ASCII characters each) and `device_id`, which must be the sending session.
- An encrypted message has no `content`, attachment, sticker, drawings, poll, contact or location, and is not a comment. `reply_to` works as usual.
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

## What the server skips

The server cannot read an envelope, so for encrypted messages it skips:

- the search index (`search.indexable` leaves out messages with an envelope),
- the link index (`chat_links`) and link previews,
- mention parsing of text (the client sends `mentions` instead),
- pin snippets in the `message_pinned` system line,
- push text (milestone 2 sends no text for these messages; text-free push follows in B4),
- the unsent queue: a refused or rate-limited envelope is not kept for a retry.

# WebSocket protocol (API contract v2)



The JSON Schemas in `websocket/client/` (client → server) and `websocket/server/` (server → client) are the source of truth. Every event has an example in `websocket/examples/`, validated against its schema by `npm run check`. TypeScript types are generated into `dist/ws-events.d.ts` (`ClientEvent`, `ServerEvent`).



## Connecting



1. `POST /api/v2/ws/ticket` (authenticated) returns `{ "ticket": "…", "expires_in": 30 }`. The ticket is single-use and short-lived, so no access token ends up in a URL or a log.

2. Open **one connection per browser tab**: `wss://<host>/api/v2/ws?ticket=<ticket>&api_version=<contract version>`. The connection carries the events of all chats of the user. `api_version` is optional and takes the place of the `X-Client-Api-Version` header, which browsers cannot send on a WebSocket.

3. The first server event is `hello` with `api_version` and `min_client_api_version`. A client that reconnects after a deploy compares them with the contract version it was built for and shows an upgrade notice instead of failing at random.

4. When the ticket is invalid or expired the server closes the connection with code `4401`. A client whose `api_version` is no longer served is closed with `4426` after `hello`.



## Close codes



| Code | Meaning | Client |

| --- | --- | --- |

| `1012` | `reconnect`: the server is restarting, or it lost its pub/sub connection and events may be missing | reconnect with backoff, then load what was missed (`after` cursor) |

| `1013` | the client did not keep up with its events, or sent more than 64 events that are not handled yet | reconnect, then catch up |

| `4401` | invalid ticket, or the session ended (logout, revoked, password changed) | get a new ticket; if that fails, sign in again |

| `4426` | the client's contract version is no longer served | show the upgrade notice |

| `4429` | the user opened more than 10 connections on this server; the oldest one is closed | do not reconnect this tab automatically |



## Envelope



Server → client:



```json

{ "type": "message", "event_id": "7217400317439950849", "chat_id": "42", "data": { "message": { "…": "…" } } }

```



Client → server:



```json

{ "type": "message", "client_temp_id": "c-1", "chat_id": "42", "data": { "type": "text", "content": "Hello!" } }

```



- All IDs are strings (Snowflake IDs do not fit into a JavaScript number).

- `event_id` is unique and increases per server; it is only for deduplication and logs.

- `chat_id` is always `null` in `hello`, `presence` and `approval_request_created`, which do not belong to a chat. `ack` and `error` repeat the `chat_id` of the client event they answer, and it is `null` for connection-level errors.

- Unknown event `type`s must be ignored by clients, so new event types are not a breaking change.

- A user who is removed from a chat (or whose chat is deleted) receives `chat_deleted` and no further events of that chat.



## Acknowledgements



Every client event except `typing` (which is not acknowledged and carries no `client_temp_id`) has a `client_temp_id` (1–64 characters, unique per client). The server answers with exactly one of:



- `ack` — `client_temp_id`, and for `message` the stored `message_id` and `created_at`. Sending the same `client_temp_id` again returns the same `ack` (idempotent), which makes retries after a reconnect safe.

- `error` — `client_temp_id` and `data.code`/`data.message`, and `data.field` when one setting or field caused it (for example `voice_video_messages`). `code` is one of the stable codes of `ErrorCode` in `openapi.yaml` (the same codes as the REST `application/problem+json` errors).



The sender also receives the broadcast `message` event with the stored message (its `client_temp_id` is included, so the client can replace its pending copy).



## Client → server events



| Type | Purpose |

| --- | --- |

| `message` | Send a message (`type` `text`, `file` or `voice`; files are referenced by `attachment_id`, never by URL; in an encrypted chat a `text` message carries `encrypted` instead of `content`, see `docs/e2ee-chats.md`) |

| `resend` | Deliver a stored but undelivered message again |

| `edit` | Edit your own text message (`content`, or a new `encrypted` envelope for an encrypted message) |

| `delete` | Delete a message for yourself (`scope: me`) or everyone |

| `read` | Mark messages as read up to `message_id` |

| `reaction_add`, `reaction_remove` | Add or remove a reaction (in an encrypted chat: `encrypted` to add, `reaction_id` to remove) |
| `thread_open`, `thread_close` | You opened or closed the comments of a channel post (`message_id`); comment events reach you only while it is open. Re-send `thread_open` at least every 2 minutes |

| `typing` | Typing, recording a voice message, choosing a sticker or sending a photo, video or file (`action`, not acknowledged). Repeat `is_typing: true` every 3 s while it lasts, send `false` when it ends |



## Server → client events



| Type | Meaning |

| --- | --- |

| `hello` | First event: `api_version`, `min_client_api_version`, `user_id` |

| `ack`, `error` | Result of a client event, references `client_temp_id` |

| `message`, `edit`, `delete` | Message created, edited or deleted; `delete` with `removed_by_moderation` when moderation removed it (the sender's copy also carries `moderation_reason`) |

| `reaction_add`, `reaction_remove` | Reactions changed (in a channel only to the reacting user's own sessions) |
| `post_stats` | Channels: merged `view_count`, `reaction_counts` and `comment_count` of posts (to online subscribers) and of comments (to users with the thread open), at most one per item every 10 s |

| `read` | A user read up to `message_id` |

| `typing` | A user is typing, recording a voice message, choosing a sticker or sending a photo, video or file (`action`); hide it after 6 s without a repeat |

| `chat_created`, `chat_deleted`, `chat_list_update` | Chat list changes |
| `history_cleared` | Messages up to `before_message_id` were cleared for you (`scope: me`) or everyone |

| `pin_update` | A message was pinned or unpinned for everyone (to all members) or only for you (`scope: me`, to your own sessions); carries `pinned_message_count` for you |

| `poll_updated` | A vote changed or a poll closed; carries the whole `Poll` as you see it (results only once you voted, for the creator, or after closing). Keep the highest `version`. In channels a vote sends it only to the voter's own sessions |
| `poll_counts` | Channels: merged vote counts of a poll (`total_voters`, `option_counts`), at most one per poll every 10 s, to online subscribers who see the results. Apply when `version` is higher; keep `my_votes` |

| `import_update` | An imported history of the chat started, finished or is being removed (to all members); reload the chat on `done` and `removing` |
| `import_sender_update` | A name of an imported history was suggested for a member, declined, confirmed or withdrawn; suggestions and declines go only to the importer and that member |
| `group_created`, `group_updated` | Group changes (members, roles, name, avatar) |
| `e2ee_setup_needed` | A group you are in was switched to end-to-end encryption and you have not finished setup (no data); only your own sessions get it, also for a muted group (`docs/e2ee-groups.md`) |
| `group_history_requested` | A member of an encrypted group you own or administer finished setup and waits for older keys (`user_id`); see `GET /groups/{chat_id}/history-requests` |

| `approval_request_created` | New request in the inbox |

| `presence` | A user came online or went offline |
| `account_status` | Your account status changed (`AccountStatus`); only your own sessions get it |

| `report_outcome` | The moderation team reviewed something you reported (`ReportOutcome`); only your own sessions get it |
| `client_settings_updated` | Your synced appearance or recent emoji changed (`ClientSettings`); only your own sessions get it |
| `wallpaper_updated` | One of your chat backgrounds changed or was removed (`WallpaperUpdatedEvent`); only your own sessions get it |
| `playlists_updated` | One of your playlists was created, changed or deleted (`PlaylistsUpdatedEvent`); only your own sessions get it |
| `e2ee_sync` | Something new for end-to-end encryption (no data): call `GET /e2ee/sync`. Sent to one session (to-device messages, a claimed key) or to all sessions of a user (device-list change); see `docs/e2ee-keys.md` |

| `user_updated` | A user you share a chat with changed their profile (`profile_version`) |
| `attachment_updated` | An optimized copy of an attachment you can see is ready (or failed): replace it in your messages |
| `call_updated` | A call of the chat changed (state, participants, epoch); carries the whole call, keep the highest `version` |
| `call_keys` | Sealed call sender keys for this session only (`docs/calls-e2ee.md`) |



## Compatibility



Adding an event type or an optional field is a MINOR change; removing or renaming an event or field, or making a field required, is MAJOR (see `docs/api-compatibility.md`). Clients must ignore unknown events and unknown fields.


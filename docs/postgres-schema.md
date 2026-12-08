# PostgreSQL schema v2

PostgreSQL holds everything except messages (those live in ScyllaDB): accounts, the relationships between
users, chats and their participants, attachment metadata and the security log.

- Migrations: `migrations/postgres/NNNNNN_name.{up,down}.sql`, applied with `make migrate-postgres`
  (`make migrate-postgres-down` rolls everything back; development only).
- Queries: `internal/store/postgres/queries/*.sql`, compiled by [sqlc](https://sqlc.dev) into
  `internal/store/postgres/sqlcdb` (generated, do not edit).
- Repositories: `internal/store/postgres` (`Store.Users()`, `Chats()`, `Attachments()`, `SecurityEvents()`).
  Feature packages depend on the interfaces in `repository.go`, not on the pool or the generated code.

## Tables

| Migration | Tables |
| --- | --- |
| `000001_users` | `users`, `user_recovery_shares` (dropped by `000018_retire_recovery_shares`) |
| `000002_user_settings` | `user_avatar_history`, `user_privacy_settings`, `user_privacy_exceptions`, `user_blocks`, `user_contact_names` |
| `000003_auth` | `user_security_settings`, `user_sessions`, `recovery_tokens` (unused, kept for rollbacks), `two_factor_challenges`, `user_2fa_recovery_codes`, `user_security_events` |
| `000004_chats` | `chats`, `participants`, `user_chat_pins`, `approval_requests` |
| `000005_attachments` | `attachments` |
| `000006_session_rotation` | `user_session_rotated_tokens` (every replaced refresh hash, for reuse detection and the parallel-refresh grace window; pruned by the worker) with indexes for age-based cleanup of it and of revoked sessions; drops `two_factor_challenges`, login challenges live in Redis |
| `000025_calls` | `calls`, `call_participants`, `call_identities`, `call_key_envelopes`, `call_start_requests`; `user_privacy_settings.calls_enabled` ([calls.md](calls.md#implementation)) |
| `000026_recovery_approval_passkey` | `webauthn_challenges.purpose` allows `recovery_approval` ([account-recovery.md](account-recovery.md#trusted-device-approval)) |
| `000028_typing_indicators` | `user_privacy_settings.typing_indicators_enabled` ([realtime.md](realtime.md#client-events)) |
| `000029_stickers` | `sticker_packs`, `stickers`, `user_sticker_packs`, `user_recent_stickers`; `attachments.purpose` allows `sticker` ([media.md](media.md#stickers)) |
| `000030_user_sticker_packs` | `sticker_packs.slug` and `hidden_at`, `sticker_pack_reports` ([media.md](media.md#stickers)) |
| `000042_chat_requests` | `participants.is_request` and the partial index `participants_requests_idx (user_id) WHERE is_request` ([chats.md](chats.md#requests-folder)) |
| `000044_user_moderation` | `user_reports`, `user_moderation`, `user_moderation_events` ([moderation.md](moderation.md#tables)) |
| `000045_message_day_counts` | `message_day_counts` ([messages.md](messages.md#day-counts)) |
| `000046_moderation_decisions` | `user_moderation.decided_by`, `decided_at`, `reason_code`, `reason_text`; reason and `staff_ref` on `user_moderation_events`; `user_reports.dismissed_at`; `hidden_by` on `sticker_packs` and `emoji_packs`; `report_outcomes` ([moderation.md](moderation.md#staff-decisions)) |
| `000047_account_review_requests` | `account_review_requests` ([moderation.md](moderation.md#review-by-a-person)) |
| `000048_content_reports` | `content_reports` ([moderation.md](moderation.md#content-reports)) |
| `000049_security_events_created_idx` | index on `user_security_events (created_at)`: the worker deletes security events older than a year (`Store.PurgeSecurityEvents`, hourly maintenance) |
| `000050_inactive_accounts` | `inactive_account_warnings`, the index `users_last_seen_idx`; `recovery_mail_queue.kind` allows `inactive_account` ([accounts.md](accounts.md#inactive-accounts)) |
| `000051_terms_acceptance` | `users.terms_version`, `terms_accepted_at` and `age_confirmed_at`, recorded at registration ([auth.md](auth.md#registration)) |
| `000055_session_device_key` | `user_sessions.device_key_thumbprint` and `device_key_bound_at`: the device key a session is bound to ([auth.md](auth.md#device-bound-sessions)) |
| `000059_appearance_sync` | `user_client_settings`, `chat_wallpapers`, `playlists`, `playlist_tracks`; `attachments.purpose` allows `chat_wallpaper` ([appearance-sync.md](appearance-sync.md)) |
| `000087_e2ee_setup_prompted_at` | `user_client_settings.e2ee_setup_prompted_at`, kept from the first write ([appearance-sync.md](appearance-sync.md#synced-settings)) |
| `000090_two_factor_enabled_at` | `user_security_settings.two_factor_enabled_at`, set when two-factor is turned on and cleared when it is turned off; for accounts with two-factor already on, filled from the last `2fa_enabled` security event, else the account's creation time ([e2ee-keys.md](e2ee-keys.md#strong-grant)) |
| `000091_client_link_previews` | `user_client_settings.link_previews`, the synced link-preview switch, `NULL` until a device saved it ([appearance-sync.md](appearance-sync.md#synced-settings)) |
| `000092_e2ee_account_data_version` | `e2ee_account_data.version`, raised on every write; the `ETag` of an entry for compare-and-swap ([e2ee-keys.md](e2ee-keys.md#compare-and-swap-on-account-data)) |

Changes compared to v1:

- Usernames are unique ignoring case (`users_username_lower_key` on `LOWER(username)`) and validated by a
  `CHECK` (`[A-Za-z0-9_]{3,32}`). The Shamir recovery material is not in `users` but in the separate
  `user_recovery_shares` table, which migration 000018 dropped after recovery keys replaced it.
- One membership model. `chats.type` is `direct` or `group`; **every** member, direct or group, is a row of
  `participants(chat_id, user_id, role, last_read_message_id, joined_at)`. There is no `user1_id`/`user2_id`
  and no `groups.admin_id`: the owner is the participant with role `owner`, and a partial unique index allows
  at most one owner per chat.
- A direct chat has a `direct_key` (`"<low id>:<high id>"`, unique, checked by a constraint), so a pair of
  users can never have two chats, whichever of them creates it. Groups have a name and no key.
- A group's `group_mode` is `group` or `channel` (migration 000065); a direct chat is always `group`.
- Channel settings (migration 000069): `chats.sensitive` (channels only) and `chats.recommendable`.
- Channel staff actions (migration 000070): `chats.suspended_at`, `chats.staff_sensitive`, `chats.public_name_locked` (channels only) and the audit table `channel_staff_actions`.
- Channel category and tags (migration 000068): `chats.category`, `chats.tags` (at most 5, GIN index for public groups), `channel_tag_blocklist`.
- Channel comments (migration 000067): `chats.comments_enabled`, `chats.comment_slow_mode`, `participants.notify_comments`, `channel_comment_counts`, `channel_posts_without_comments` and `channel_comment_bans`. The comments themselves are in ScyllaDB ([messages.md](messages.md#tables)).
- Channel post stats (migration 000066): `channel_reactions`, `channel_reaction_counts` (kept by a trigger on `channel_reactions`) and `channel_post_views`, all removed with their chat ([chats.md](chats.md#channels)).
- `last_read_message_id` is a plain `BIGINT` without a foreign key: messages live in ScyllaDB.
- Every timestamp is `TIMESTAMPTZ` with a `now()` default; `updated_at` columns are kept by a trigger.
- Attachments store a storage key and metadata only. `duration` is in seconds, `waveform` a `SMALLINT[]`.
- Encrypted media (migration 000076): `attachments.encrypted` and `attachments.part` (only on encrypted rows, which
  may have an empty `filename`), the same two columns on `upload_sessions`, and `content_report_files`, the wrapped
  keys of reported encrypted files, removed with their report ([e2ee-media.md](e2ee-media.md#reported-files)).
- Encrypted groups (migration 000077): the function `e2ee_ready(user_id)`, `chats.encrypted_until` (groups only),
  `chats.history_for_link_joins`, `participants.history_pending` with a partial index. Check constraints allow
  `encrypted_since` only on direct chats and groups that are not channels, and no public name while a group is
  encrypted ([e2ee-groups.md](e2ee-groups.md)). The down migration refuses while encrypted groups exist.
- Key bundles (migration 000078): `attachments.recipient_id` (`ON DELETE SET NULL`) and purpose `key_bundle`, which must
  be encrypted, have a `chat_id` and no `part`; only bundles have a recipient. Partial indexes on `recipient_id` and on
  `created_at` of bundles. `upload_sessions.chat_id` and `recipient_id` carry the target to `complete`. Account
  deletion deletes the bundles of the account in its transaction ([e2ee-keys.md](e2ee-keys.md)). The down migration
  refuses while bundles or bundle sessions exist.

## Foreign keys and account deletion

Every foreign key has an explicit `ON DELETE` rule (a test fails otherwise):

| Rule | Used for |
| --- | --- |
| `CASCADE` | everything that belongs to a user or to a chat: settings, sessions, tokens, security events, blocks, pins, participants, approval requests, attachments of a chat |
| `SET NULL` | authorship that survives its author: `chats.created_by`, `attachments.uploader_id` |

`UserRepository.DeleteAccount` runs in one transaction:

1. Locks the user, then every chat that references the user as member, creator, uploader, invitation party or
   pinner (in chat-id order, so concurrent deletions and ownership transfers rarely conflict or act on stale roles).
2. Deletes the user's direct chats (they cannot outlive one side).
3. For every group the user owns, hands the group to the next admin, then moderator, then the member who has
   been there longest, and removes the user from it. A group without anyone else is deleted.
4. Deletes the user; all remaining rows cascade.

The rows of the deleted chats are gone afterwards, so the call **returns the storage keys of their attachments**
and the caller deletes the objects from object storage. Files the user uploaded to chats that survive stay,
without an uploader.

## Data access rules

- One `pgxpool.Pool` per process (`POSTGRES_MAX_CONNS`). Every repository call runs under a timeout
  (`POSTGRES_QUERY_TIMEOUT`); a transaction counts as one call.
- Multi-step operations are transactions: creating a group with members, ownership transfer, deleting a chat or
  an account. ''s membership lock the chat row first, so they run one after another.
- A transaction that PostgreSQL aborts for a deadlock or serialization failure is retried from the start, up to
  4 attempts within the call timeout. Cascades across rows of several users (blocks, contact names, privacy
  exceptions, invitations) cannot all be ordered up front, so the retry is what guarantees an account deletion
  finishes; transaction bodies therefore keep no state between attempts.
- Errors are sentinels (`ErrNotFound`, `ErrUsernameTaken`, `ErrAlreadyParticipant`, `ErrInvalid`, ...). They
  name constraints, never the offending values.

## Adding a migration

1. Add `NNNNNN_name.up.sql` and `.down.sql` (the next number; the down file must undo the up file exactly).
2. Add or change queries in `internal/store/postgres/queries/`.
3. `make generate` and commit the changes to `sqlcdb/`; CI fails when they are out of date.
4. Never edit a migration that was released; add a new one.

## Tests

Database tests skip unless `TEST_DATABASE_URL` points at a server where they may create databases, for example
the dev stack: `TEST_DATABASE_URL=postgres://postgres:...@localhost:5432/postgres?sslmode=disable go test ./...`.
Each test creates a database of its own with the full schema and drops it afterwards. They cover the migrations
(up, down, up), the foreign key rules and indexes, and the repositories including account deletion.

## Open points

- The index list of MSGC-51 was not available when this was written; the indexes were derived from the access
  patterns of the v1 backend (every foreign key column is indexed, plus partial unique indexes for rules).
  Compare with MSGC-51 and add what is missing in a new migration.

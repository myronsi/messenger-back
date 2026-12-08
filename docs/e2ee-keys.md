# E2EE key server

Milestone 1 of end-to-end encryption: the server stores public keys and passes encrypted messages between devices. It never sees a private key or a decrypted message. Clients use `@matrix-org/matrix-sdk-crypto-wasm` (vodozemac); the endpoints under `/api/v2/e2ee` keep the Matrix request and response shapes so the SDK's outgoing requests map onto them one to one.

The front end keeps the setup flow behind a flag until milestone 2, so production holds no key data in milestone 1.

Milestone 2, encrypted direct chats, is in `docs/e2ee-chats.md`.

## Identities

| Matrix name | Here |
|---|---|
| `user_id` | `@<user id>:<E2EE_SERVER_NAME>` |
| `device_id` | the session UUID |

`E2EE_SERVER_NAME` has no default in the app: while it is empty the `/e2ee` endpoints answer `501` and nothing is stored. Each installation sets its own brand-neutral name once: production `messenger`, staging `messenger-staging`, the development stack `messenger-dev` (`.env.example`; `compose.dev.yaml` uses it when `.env` sets no name). `deploy.sh` prints which name it deploys with and refuses a malformed one. The name is part of every signed key, so **it must never change once keys exist**: a new name makes every stored signature invalid.

A device exists from its first `keys/upload` with `device_keys` until its session ends. Revoke, logout, "sign out other sessions" and recovery delete it at once (`SessionsEnded`); the worker also removes devices of expired sessions.

## Endpoints

| Operation | Path | Re-auth |
|---|---|---|
| uploadE2EEKeys | `POST /e2ee/keys/upload` | |
| queryE2EEKeys | `POST /e2ee/keys/query` | |
| claimE2EEKeys | `POST /e2ee/keys/claim` | |
| uploadE2EESigningKeys | `POST /e2ee/keys/device-signing/upload` | replacing an existing key (strong) |
| uploadE2EESignatures | `POST /e2ee/keys/signatures/upload` | |
| sendE2EEToDevice | `PUT /e2ee/to-device/{event_type}/{txn_id}` | |
| syncE2EE | `GET /e2ee/sync?since=` | |
| get/putE2EEAccountData | `/e2ee/account-data/{type}` | changing existing content |
| get/createE2EEBackup | `/e2ee/room-keys/version` | replacing the current version (strong) |
| getE2EEBackup / updateE2EEBackup | `/e2ee/room-keys/version/{version}` | changing `auth_data` |
| deleteE2EEBackup | `POST /e2ee/room-keys/version/{version}/delete` | always (strong) |
| get/putE2EEBackupKeys | `/e2ee/room-keys/keys?version=` (GET is paged: `from`, `limit`, `next_batch`) | |
| reauthenticateE2EE | `POST /e2ee/reauth` | is the re-auth |

Re-auth is an `auth` object in the body: `{"password": "...", "code": "..."}` or `{"recovery_verifier": "...", "code": "..."}`, never both. The code is the two-factor code or a backup code and is needed only when two-factor is on. A wrong password, verifier or code answers `403 invalid_credentials` or `403 invalid_two_factor_code`; during the 24-hour delay after an account recovery it answers `409 conflict`.

A successful re-auth opens a **grant** for the calling session: for 5 minutes (`expires_in: 300`, not extended by use) every protected write of that session works without `auth`. `POST /e2ee/reauth` takes the same object and only opens the grant, so a setup flow asks for the password once and then sends several protected writes. A successful `POST /me/recovery-key` opens the same grant, so setup does not need a second two-factor code (a used TOTP code is refused). The grant lives in Redis (`<ns>:reauth:<session id>`), belongs to one session and ends with it: revoke, logout and recovery delete it. Without `auth` and without a grant the protected write answers `403 reauth_required`.

Registration and every completed sign-in open the same grant for the new session: password sign-in without two-factor, the two-factor step (`POST /auth/login/2fa`), passkey sign-in, and `POST /auth/session-limit/resolve` for one of those. The grant starts only once the session exists, so a password waiting for its two-factor code opens nothing. A QR sign-in, an account recovery and any sign-in during the 24-hour delay after a recovery open no grant. A client can therefore set up or reset history protection right after signup or sign-in without asking for the password again; after 5 minutes it asks as before.

| Grant opened by | Protected `e2ee` writes without `auth` | `POST /me/recovery-key` without `password` |
|---|---|---|
| Registration, password, two-factor or passkey sign-in, session-limit step for one of those | yes | yes, once: the key change replaces the sign-in grant with an ordinary one |
| `POST /e2ee/reauth` (password or recovery verifier) | yes | no |
| `POST /me/recovery-key` | yes | no |
| QR sign-in, account recovery, sign-in during the 24 hours after a recovery | no grant | no |

A sign-in grant is stored as `<user id>:signin` under the same Redis key (`<user id>:signin:strong` after a strong two-factor sign-in), a strong grant as `<user id>:strong`, every other grant as `<user id>`. Without `password`, `POST /me/recovery-key` still needs `code` while two-factor is on (`401 two_factor_required`), and without a sign-in grant it answers `403 invalid_credentials` as before.

### Strong grant

Replacing cross-signing keys, creating a backup over an existing one and deleting a backup reset the account's identity or throw away its history, so they need a **strong** grant (decided 7 Dec, L136). Without `auth` and without any grant they answer `403 reauth_required`; with an ordinary grant or an `auth` that is not strong, `403 strong_reauth_required`. The first cross-signing upload and the first backup need only the session, as before.

| Proof | Strong |
|---|---|
| Password and the two-factor code (or a backup code), two-factor on for at least 24 hours | yes |
| Recovery verifier of a key set at least 24 hours ago (plus the code while two-factor is on) | yes |
| `POST /me/recovery-key` with the code, two-factor on for at least 24 hours | yes |
| Sign-in through the two-factor step (`POST /auth/login/2fa`), two-factor on for at least 24 hours | yes |
| Password alone (no two-factor) | no |
| Two-factor turned on, or the recovery key set, in the last 24 hours | no |
| Registration, password or passkey sign-in | no |

With only the password someone can turn on two-factor or set a new recovery key; the 24 hours keep such a fresh factor from counting, and the owner sees the `2fa_enabled` or `recovery_key_changed` notice in that time. `POST /e2ee/reauth` answers `strong: true` or `false`, so a client knows before the write whether it must ask for the other factor. An account with neither factor (or only fresh ones) cannot reset its identity until one is 24 hours old; the client says so and offers to turn on two-factor. Re-signing a backup (`PUT /room-keys/version/{version}`) and changing secret storage need an ordinary grant. Two-factor's start time is `user_security_settings.two_factor_enabled_at`; the recovery key's is `user_recovery_keys.created_at` (reset by every key change and recovery).

The 24 hours are `AUTH_STRONG_FACTOR_AGE` (default `24h`). Only the CI and e2e stacks set it lower (`0s`), because their accounts are minutes old and the "changed identity" smoke must reset one. With `APP_ENV=production`, which staging also uses, the API refuses to start with any other value than `24h`, so it cannot be lowered on staging or production by mistake. `0s` lets a fresh factor count; the password alone, registration and password or passkey sign-in still never do.

`recovery_verifier` proves the recovery key without sending it. The client makes the key as 32 random bytes K and shows it as 52 base32 characters in groups of 4. It sends `verifier = HKDF-SHA-256(K, salt empty, info "messenger/recovery/login-verifier/v1", 32 bytes)` as unpadded base64url (43 characters) and derives the secret storage key with `info "messenger/recovery/secret-storage/v1"`, so the server never learns the storage key. Only keys made this way (`kind: device`, `docs/account-recovery.md`) can re-auth with a verifier; with a server-made key the client uses the password.

Delete is a `POST` because it carries `auth` in the body.

There is no `DELETE /room-keys/keys`: without re-auth it would let a stolen session wipe the backup, and with re-auth it does nothing that deleting the version does not do.

Backup versions count from 1 for each user, so a version number says nothing about other users.

## What the server checks

- One-time and fallback keys: algorithm `signed_curve25519` only, one fallback key per device.
- Device keys: `user_id` and `device_id` match the caller, and the device's own ed25519 signature verifies. A device cannot change its identity keys later (`409`). The `unsigned` part, which holds the device name, is dropped before storing.
- Cross-signing keys: one ed25519 key each, the right usage, self-signing and user-signing keys signed by the master key. A new master key needs new self-signing and user-signing keys in the same request.
- Signatures: a signature of an own device must come from the own self-signing key, a signature of the own master key from one of the own devices, a signature of another user's master key from the own user-signing key. The signed content must equal the stored key. Others fail per key (`M_INVALID_SIGNATURE`, `M_NOT_FOUND`) without failing the request.
- To-device event types start with `m.`, `org.matrix.` or `io.messenger.`.
- Account data types are only secret storage: `m.secret_storage.default_key`, `m.secret_storage.key.*`, `m.cross_signing.*`, `m.megolm_backup.v1`.

### Compare-and-swap on account data

Two devices that read, merge and write the same entry (passkey unlock enroll and remove, "set up again") would otherwise overwrite each other (L116). `GET` and `PUT /e2ee/account-data/{type}` answer an `ETag`: the entry's `version` in quotes (`"7"`), raised by every write (migration 000092; existing entries start at 1). The client sends it back:

| Request | Entry | Answer |
|---|---|---|
| `If-Match: "7"` | at version 7 | written, new `ETag` (same content: nothing written, same `ETag`) |
| `If-Match: "7"` | at another version, or missing | `412 precondition_failed` |
| `If-None-Match: *` | missing | created, `ETag: "1"` |
| `If-None-Match: *` | exists | `412 precondition_failed` |
| neither | any | written as before, last write wins |

On `412` the client reads again, merges and retries. A malformed header (unquoted, weak `W/`, a list, `If-Match: *`, any `If-None-Match` but `*`, both headers) answers `400 invalid_request`. Order: `401`, `403 reauth_required`, `412`, `409 limit_reached`; the precondition comes before the "same content" shortcut, so a stale tag answers `412` even when the content equals the stored one. The check runs again in the write's transaction under the per-user account-data lock, so two writes with the same tag cannot both pass. CORS allows `If-Match` and `If-None-Match` and exposes `ETag`.
- Backup `auth_data.public_key` must be a string. Updates cannot change the algorithm or the public key. Backup keys are replaced only by a better copy (verified first, then the lower first message index, then the lower forwarded count).

## Who can see whom

Query, claim and to-device reach only the caller's own user, users who share a **direct** chat with the caller (pending requests included) and users who share an **encrypted group** with the caller: a group (not a channel) with `encrypted_since` set and `encrypted_until` empty. Plain groups of any size, channels and groups that were switched off never count, and a member who leaves or is removed drops out at once. A block in either direction hides the users from each other, including from each other's `device_lists.changed` and `e2ee_sync`. Unknown or hidden users get an empty answer, never an error, so the answer does not reveal whether a user exists. Other users never see device names or another user's user-signing key, and a signature made with a user-signing key is visible only to its signer.

The same rule decides whose device-list changes reach the caller (`device_lists.changed`, `e2ee_sync`). All three peer queries (`ChangedE2EEDeviceListUsers`, `E2EEPeers`, `ListE2EEPeersOfUser`) share one condition and start from the caller's `participants` rows (`participants_user_idx`), then the co-members by `participants_pkey`; with a seeded group of 1,000 members none of them scans `participants` sequentially (`TestE2EEPeerQueriesUseParticipantIndexes`).

## Sync

`GET /e2ee/sync` returns to-device events, changed device lists and the one-time key counts. `next_batch` is `v1.<to-device position>.<device-list position>`. Sending it back as `since` deletes the events up to that position. `to_device.more` says more events wait: sync again at once. Device-list changes are kept for 30 days; an older `since` lists the caller and every peer as changed.

Positions follow commit order, so acknowledging a position never skips a message that was still being written:

- To-device: each device has its own counter in `e2ee_devices.to_device_seq`. A sender locks the receiving devices' rows, takes the next numbers and commits; a second sender to the same device waits for that commit.
- Device lists: one counter row, `e2ee_device_list_stream`, locked by every change for the rest of its transaction. Changes are rare (new device, new cross-signing keys, signatures, sign-out), so the short wait does not matter.

A signature made with the user-signing key is a change only for its signer (`only_for`), so other users learn nothing about who verified whom.

The realtime event `e2ee_sync` (no data) tells a session to sync: sent to the receiving sessions after a to-device message or a claim, and to the user and peers after a device-list change (a new device, new cross-signing keys, a signature of an own key, a sign-out). A signature of another user's key nudges only the signer.

## Limits

| What | Limit |
|---|---|
| One-time keys per device | 100 |
| Keys per upload | 100 |
| Users per query | 1,000 |
| To-device messages per request | 1,000 |
| Size of one to-device message | 64 KiB |
| Inbox per device | 10,000 entries / 64 MiB, at most 200 from one other user (messages over it are dropped and logged as `e2ee to-device inbox full`); `Config.InboxEntries` and `InboxBytes` can lower it. The entry and byte counts are kept on the device row (`e2ee_devices.to_device_entries`, `to_device_bytes`) by triggers on every insert and delete, so a send reads them from the rows it locks instead of counting the inboxes; the per-sender count is read before the lock and may run over by the number of that sender's sends in flight |
| To-device requests | 120 per minute per user, burst 120 (`429` with `Retry-After`) |
| Key bundle | 100 MiB; 30 uploads per hour per user, burst 10 |
| Events per sync | 100 |
| Account data | 64 KiB per type, 32 types and 256 KiB per user |
| Backup `auth_data` | 16 KiB |
| Backup | 100,000 keys / 128 MiB |
| One backup key | 8 KiB |
| Backup keys per upload | 1,000 |
| Backup keys per page | 1,000 |

Every request body is also capped by `HTTP_MAX_BODY_BYTES` (1 MiB). Limits answer `409 limit_reached`, except the one-time keys per device: `keys/upload` stores the one-time keys that fit under the cap, ignores the rest, still stores the device and fallback keys of the same request and answers `200` with the real `one_time_key_counts`, so the client sees the count and stops uploading. An ignored key can never be claimed. Every endpoint has its own Redis rate limit per user, except sync, which is limited per session so one device cannot use up another's budget. Reading backup keys allows 120 pages an hour.

## Key bundles

A key bundle carries the room keys of an encrypted group from one member to another, for example the history for a member who just finished setup (`docs/e2ee-groups.md`). It is an encrypted upload (`POST /attachments` or an upload session) with `purpose: key_bundle`, `kind: file`, `chat_id` and `recipient_id`, sent before the file part.

- Upload: the group must be encrypted now and not a channel, and both the uploader and the recipient must be members (`403` otherwise). An upload session checks this again on `complete`.
- Download: only the uploader and the recipient, only while both are members of the group, and only for 30 days. Everyone else gets `404`, as for any attachment they cannot see.
- Clean-up: the 24-hour clean-up of unused uploads skips bundles (they have a `chat_id`). The media maintenance run deletes bundles 30 days after upload, and bundles whose uploader or recipient account is gone. Deleting either account deletes the bundles in the same transaction; leaving the group only blocks the download, and the 30-day purge removes the row and object. Deleting the group deletes its bundles with its other attachments.
- Switching the group off (`docs/e2ee-groups.md`): new bundle uploads answer `403`, but bundles uploaded before stay downloadable by their uploader and recipient under the rules above until the 30-day purge. They hold room keys only for messages from the encrypted period, which stay envelopes.

## Retention

The worker deletes, each maintenance run and in batches of 1,000: devices of ended sessions (with the signatures of and by those devices), to-device events older than 30 days, to-device transaction ids older than 24 hours, and device-list changes older than 30 days. Sign-out normally deletes the device at once; the worker catches sessions that simply expired. It records the device-list change but sends no `e2ee_sync`: peers see it on their next sync.

## Stored data

All in PostgreSQL (migrations 000071 and 000072; 000073 makes positions commit-ordered and backup versions per user):

| Table | Holds |
|---|---|
| `e2ee_devices` | public device keys, per session |
| `e2ee_one_time_keys`, `e2ee_fallback_keys` | public one-time and fallback keys |
| `e2ee_cross_signing_keys`, `e2ee_signatures` | public cross-signing keys and signatures |
| `e2ee_device_list_changes` | which user's keys changed, as a stream |
| `e2ee_to_device`, `e2ee_to_device_txns` | encrypted messages waiting for a device; transaction ids for retries |
| `e2ee_account_data` | secret storage, encrypted by the client |
| `e2ee_backup_versions`, `e2ee_backup_keys` | the encrypted room-key backup |
| `attachments` (`purpose = 'key_bundle'`) | encrypted key bundles with `chat_id` and `recipient_id`, 30 days (migration 000078) |

Everything a client uploads is either public or encrypted with a key the server never sees. Deleting an account deletes it all through foreign keys. That includes the to-device inbox of each of its devices and the to-device messages it sent that were not fetched yet; deleting a device, by sign-out or by the worker for an ended session, deletes its inbox too (`TestE2EEInboxGoesWithTheDeviceTheSessionAndTheAccount`). Its direct chats are deleted in the same transaction, so no peer can encrypt to it afterwards; telling peers through `device_lists.left` comes with group chats (milestone 4).

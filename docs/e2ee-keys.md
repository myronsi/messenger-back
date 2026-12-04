# E2EE key server

Milestone 1 of end-to-end encryption: the server stores public keys and passes encrypted messages between devices. It never sees a private key or a decrypted message. Clients use `@matrix-org/matrix-sdk-crypto-wasm` (vodozemac); the endpoints under `/api/v2/e2ee` keep the Matrix request and response shapes so the SDK's outgoing requests map onto them one to one.

The front end keeps the setup flow behind a flag until milestone 2, so production holds no key data in milestone 1.

## Identities

| Matrix name | Here |
|---|---|
| `user_id` | `@<user id>:<E2EE_SERVER_NAME>` |
| `device_id` | the session UUID |

`E2EE_SERVER_NAME` defaults to `messenger`. It is part of every signed key, so **it must never change** once keys exist: a new name makes every stored signature invalid. It is brand-neutral on purpose.

A device exists from its first `keys/upload` with `device_keys` until its session ends. Revoke, logout, "sign out other sessions" and recovery delete it at once (`SessionsEnded`); the worker also removes devices of expired sessions.

## Endpoints

| Operation | Path | Re-auth |
|---|---|---|
| uploadE2EEKeys | `POST /e2ee/keys/upload` | |
| queryE2EEKeys | `POST /e2ee/keys/query` | |
| claimE2EEKeys | `POST /e2ee/keys/claim` | |
| uploadE2EESigningKeys | `POST /e2ee/keys/device-signing/upload` | replacing an existing key |
| uploadE2EESignatures | `POST /e2ee/keys/signatures/upload` | |
| sendE2EEToDevice | `PUT /e2ee/to-device/{event_type}/{txn_id}` | |
| syncE2EE | `GET /e2ee/sync?since=` | |
| get/putE2EEAccountData | `/e2ee/account-data/{type}` | changing existing content |
| get/createE2EEBackup | `/e2ee/room-keys/version` | replacing the current version |
| getE2EEBackup / updateE2EEBackup | `/e2ee/room-keys/version/{version}` | |
| deleteE2EEBackup | `POST /e2ee/room-keys/version/{version}/delete` | always |
| get/putE2EEBackupKeys | `/e2ee/room-keys/keys?version=` | |

Re-auth is an `auth` object in the body: `{"password": "...", "code": "..."}`. The code is the two-factor code or a backup code and is needed only when two-factor is on. A missing `auth` answers `403 reauth_required`; a wrong password or code answers like the other password checks.

Delete is a `POST` because it carries `auth` in the body.

## What the server checks

- Device keys: `user_id` and `device_id` match the caller, and the device's own ed25519 signature verifies. A device cannot change its identity keys later (`409`). The `unsigned` part, which holds the device name, is dropped before storing.
- Cross-signing keys: one ed25519 key each, the right usage, self-signing and user-signing keys signed by the master key. A new master key needs new self-signing and user-signing keys in the same request.
- Signatures: a signature of an own device must come from the own self-signing key, a signature of the own master key from one of the own devices, a signature of another user's master key from the own user-signing key. The signed content must equal the stored key. Others fail per key (`M_INVALID_SIGNATURE`, `M_NOT_FOUND`) without failing the request.
- To-device event types start with `m.`, `org.matrix.` or `io.messenger.`.
- Account data types are only secret storage: `m.secret_storage.default_key`, `m.secret_storage.key.*`, `m.cross_signing.*`, `m.megolm_backup.v1`.
- Backup updates cannot change the algorithm or `auth_data.public_key`. Backup keys are replaced only by a better copy (verified first, then the lower first message index, then the lower forwarded count).

## Who can see whom

Query, claim and to-device reach only the caller's own user and users who share a **direct** chat with the caller (pending requests included). A block in either direction hides the users from each other. Unknown or hidden users get an empty answer, never an error, so the answer does not reveal whether a user exists. Other users never see device names or another user's user-signing key, and a signature made with a user-signing key is visible only to its signer.

Group chats join in milestone 4.

## Sync

`GET /e2ee/sync` returns to-device events, changed device lists and the one-time key counts. `next_batch` is `v1.<to-device position>.<device-list position>`. Sending it back as `since` deletes the events up to that position. Device-list changes are kept for 30 days; an older `since` lists the caller and every peer as changed.

The realtime event `e2ee_sync` (no data) tells a session to sync: sent to the receiving sessions after a to-device message or a claim, and to the user and peers after a device-list change.

## Limits

| What | Limit |
|---|---|
| One-time keys per device | 100 |
| Keys per upload | 100 |
| Users per query | 1,000 |
| To-device messages per request | 1,000 |
| Size of one to-device message | 64 KiB |
| Inbox per device | 1,000 entries / 8 MiB (new messages to a full inbox are dropped and logged) |
| Events per sync | 100 |
| Account data | 64 KiB per type |
| Backup `auth_data` | 16 KiB |
| Backup | 100,000 keys / 128 MiB |
| One backup key | 8 KiB |
| Backup keys per upload | 1,000 |

Every request body is also capped by `HTTP_MAX_BODY_BYTES` (1 MiB). Limits answer `409 limit_reached`; every endpoint has its own Redis rate limit per user.

## Retention

The worker deletes, each maintenance run: devices of ended sessions, to-device events older than 30 days, to-device transaction ids older than 24 hours, and device-list changes older than 30 days.

## Stored data

All in PostgreSQL (migrations 000071 and 000072):

| Table | Holds |
|---|---|
| `e2ee_devices` | public device keys, per session |
| `e2ee_one_time_keys`, `e2ee_fallback_keys` | public one-time and fallback keys |
| `e2ee_cross_signing_keys`, `e2ee_signatures` | public cross-signing keys and signatures |
| `e2ee_device_list_changes` | which user's keys changed, as a stream |
| `e2ee_to_device`, `e2ee_to_device_txns` | encrypted messages waiting for a device; transaction ids for retries |
| `e2ee_account_data` | secret storage, encrypted by the client |
| `e2ee_backup_versions`, `e2ee_backup_keys` | the encrypted room-key backup |

Everything a client uploads is either public or encrypted with a key the server never sees. Deleting an account deletes it all through foreign keys.

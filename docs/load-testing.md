# Load tests

k6 scripts in `loadtest/` measure the targets of #55 against a running stack. They need users with tokens, which `loadtest/seed` creates (it also seeds the encrypted group of 1,000 for the E2EE measurement, below); run everything against a test or staging environment, never production. The seed refuses to run unless `APP_ENV=test`, or `-allow-env <env>` names the environment it is meant for (staging, which runs with `APP_ENV=production`, needs `-allow-env production` and a deliberate shell).

| Script | Measures | Target |
|---|---|---|
| `websockets.js` | idle WebSockets held open | 10 000 per API instance, none closed early |
| `messages.js` | send → delivery to the partner over WebSockets | p99 under 150 ms at 500 messages/s |
| `reads.js` | history pages, searches | p99 under 50 ms (history), under 300 ms (search) |
| `channel.js` | one channel post → delivery to every online subscriber over WebSockets | delivery p99 under 1 s, poster's ack p99 under 500 ms, at least 90 % delivered |

## Running

1. Start the stack (`make up`, or staging), with the API's environment in the shell.
2. Seed users, which share direct chats in pairs:

   ```sh
   LOADTEST_PASSWORD=<a long random string> go run ./loadtest/seed -users 1000 -out loadtest/users.json
   ```

   The seed registers `load_00000…` (logging in when they exist, with the same password). Each user comes from an address of its own, so the per-address limits of registration and login are respected rather than switched off. The file holds access tokens and is readable for its owner only; delete it after the run.
3. Run a script (k6 opens `users.json` next to the scripts unless `-e USERS=<absolute path>`):

   ```sh
   k6 run -e BASE_URL=http://localhost:8080/api/v2 -e VUS=1000 -e HOLD=300 loadtest/websockets.js
   ```

   For `channel.js`, seed one channel instead of pairs: `-channel 10000` makes `load_00000` its owner, the other
   seeded users its subscribers with tokens, and adds silent subscribers without tokens (`loadsub_…`) up to 10,000,
   so 1,000 users are 10 % online. The seed logs users in 8 at a time (about 90 s for 1,000 on a laptop).

   ```sh
   LOADTEST_PASSWORD=… go run ./loadtest/seed -users 1000 -channel 10000 -out loadtest/users.json
   k6 run -e VUS=1000 -e RATE=1 -e DURATION=90 -e RAMP=20 loadtest/channel.js
   ```

   The sockets open over `RAMP` seconds: on Windows, a thousand connections at once to a Docker Desktop port were
   refused ("actively refused it") before they reached the API.

   Access tokens live for 15 minutes (`auth.AccessTokenTTL`): seed again right before every run, and keep runs shorter than that.

Every script fails when it measured nothing: a ticket that could not be had, a socket that closed early, fewer `hello` events than sockets, or (in `messages.js`) fewer than 90 % of the sent messages delivered.

## Encrypted group of 1,000 (E2EE milestone 4)

The milestone 4 measurement (a member leaves an encrypted group of 1,000) needs members whose keys look real to the senders' `OlmMachine`, but who never run an app. `-e2ee-group N` seeds them instead of direct chats. It needs `E2EE_SERVER_NAME`. The seed writes the groups straight into the database and allows up to 1,000 members, above the API cap of 500 for encrypted groups, so the measurement can still run at 1,000; a switch group of more than 500 cannot be switched through the API (`409 limit_reached`), its preview still works.

```sh
LOADTEST_PASSWORD=… go run ./loadtest/seed -e2ee-group 1000 -unready 300 -out loadtest/e2ee-group.json
```

| Account | Made how | Keys |
|---|---|---|
| `e2eload_s000…` (`-senders`, default 10) | registered with `LOADTEST_PASSWORD`; `e2eload_s000` owns the groups | none: the measurement harness logs in and sets them up |
| `e2eload_m0000…` (the other members) | user rows without a password, sessions made directly | per device: ed25519 and curve25519 keys, `-otks` signed one-time keys (default 50) and a signed fallback key, all through the E2EE service's own checks; per user: master, self-signing and user-signing keys, every device signed by the self-signing key, and a backup version, so `e2ee_ready()` is true |
| `e2eload_u0000…` (`-unready`) | user rows without a password | none |

- Silent members have 1 or 2 devices each. `-heavy 5` gives the first 5 % of them 20 devices (run 2, the worst case).
- `E2EE load group` is encrypted and holds every sender and silent member. With `-unready N`, `E2EE load switch group` is a plain group of the same size: the senders, the first silent members and the N members without keys (the switch preview of L54 and run 5).
- The cross-signing keys come from `LOADTEST_PASSWORD` and the username, so a second run with the same password finds the accounts and groups, adds only the missing devices and signs them with the same keys. Add `-heavy 5` to the first command to turn run 1's group into run 2's.
- The output file names the groups and senders; it holds no tokens or passwords.

`-report` prints the database checks for the seeded groups. It only reads, so it can run before and after a measurement. Run it once autovacuum has analyzed the new rows (or after `ANALYZE`): plans made on stale statistics say nothing.

```sh
go run ./loadtest/seed -report -out loadtest/e2ee-group.json
```

- L54: `EncryptionPreview` time for both groups, and the plan of `ListNotReadyMembers`, which calls `e2ee_ready()` once per member.
- L59: `EXPLAIN (ANALYZE, BUFFERS)` and the time of the three peer queries (`ChangedE2EEDeviceListUsers`, `E2EEPeers`, `ListE2EEPeersOfUser`) for a silent member and for the owner, with the real SQL from `sqlcdb`. Each says whether it scans `participants` sequentially.
- L63: to-device inbox entries and bytes in total, the five fullest devices and users (numbers only, no ids), and the size of `e2ee_to_device` and of the database. The per-device cap is 10,000 entries / 64 MiB.

`-delete` deletes every `e2eload_` account through the same store call as a staff deletion: sessions, keys, inboxes, memberships and the then empty groups go with them. Stored objects of those accounts (for example key bundles uploaded during a measurement) stay in the object storage.

On a developer PC against the test databases (`scripts/test-deps.sh`): 1,000 members with 1,485 devices in 25 s, then `-heavy 5` added 925 devices in 11 s; `-delete` removed the 1,300 accounts in 52 s. After `ANALYZE`, the preview took 53-63 ms (median) and the peer queries 3.5-8 ms, none with a sequential scan of `participants`.

On staging the seed runs where the API's environment and network are, with `-allow-env production`, by the Release and ops role; it reaches PostgreSQL and Redis only. Build it with `GOOS=linux GOARCH=amd64 go build -o seed ./loadtest/seed`.

## What limits the numbers

- **Per-user send limit:** 30 messages per 10 s, bursts of 20 (shared by WebSocket and HTTP sends). For `messages.js`, keep `RATE / VUS` below 3, for example 400 users for 500 messages/s.
- **Per-user search limit:** 60 per minute, bursts of 20. `reads.js` spreads its requests over all users; seed enough users that `RATE / 10` searches per second stay below one per user per second.
- **Sockets per client machine:** the load generator needs enough ephemeral ports and file descriptors for 10 000 sockets (`ulimit -n`); spread larger runs over several k6 instances.
- **Slow consumers:** a client that falls behind its send buffer (`WS_SEND_BUFFER`, 256 events) is closed with `1013`. That shows up as `ws_closed_early`.

## Results

The cutover is complete. These capacity targets still need dedicated measurement on staging; completion of migration and functional smoke checks does not establish load capacity. Record each run here: date, commit, environment (instances, CPU, memory), parameters and the k6 summary of the thresholds.

| Date | Run | Environment | Result |
|---|---|---|---|
| 2026-10-10 | smoke of all three scripts (40 users) | one API and one worker on a laptop; PostgreSQL, Redis, ScyllaDB and Elasticsearch in local containers; k6 2.3.0 | 40/40 sockets held; delivery p99 69 ms at 40 messages/s (ack p99 75 ms); history p99 23 ms and search p99 43 ms at 20 + 2 requests/s; no errors |

| 2026-11-29 | `channel.js`: channel of 10,000, 1,000 sockets (10 % online), 1 post/s for 90 s | one API and one worker built from the branch in a separate compose project on a developer PC (AMD Ryzen AI 7 PRO 450), k6 2.4.0 on the same PC; another session's dev stack and five kind clusters were running | **before #282** (each post rendered per subscriber): ack p50/p95/p99 296/533/661 ms, delivery 260/484/630 ms. **With #282** (rendered once, online only): ack 128/229/391 ms, delivery 106/212/761 ms. Both runs delivered 88,911 of 88,911 (89 posts × 999 sockets), no errors. The delivery p99 of the second run comes from a handful of the 89 posts (max 804 ms vs 767 ms) on a shared machine |

The smoke run only shows that the scripts and the stack work end to end; its load is far below the targets.

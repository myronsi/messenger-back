# Encrypted groups

Milestone 4 of end-to-end encryption: a group can be end-to-end encrypted, from creation or by switching it later.
Messages, edits and media work as in encrypted direct chats ([e2ee-chats.md](e2ee-chats.md),
[e2ee-media.md](e2ee-media.md)); this page covers what is different for groups. Like milestones 2 and 3 it runs only
while the server has `E2EE_SERVER_NAME` (`501` otherwise).

## Ready users

A user is **ready** when they uploaded a master and a self-signing cross-signing key and have a current (not
deleted) key backup version. The SQL function `e2ee_ready(user_id)` (migration 000077, self-signing key since
000088) is the one definition; batch queries and the membership guard use it. The server calls the ready hook after
every upload that adds a missing master or self-signing key and after every backup created while none was current,
so the user who completes the setup in any order and any number of steps gets their history requests.

## Who can be in an encrypted group

| Rule | Answer |
|---|---|
| more than 500 members (create, add, accept an invitation, join by link) | `409 limit_reached` |
| a user who is not ready is added, or is in `member_ids` of a new encrypted group | an invitation instead (approval request) |
| a user who is not ready accepts an invitation or joins by link | `409 e2ee_not_ready` |
| members who were already in the group when it switched | stay members, whether ready or not |
| a public name (`PUT /groups/{chat_id}/public-name`) | `409 chat_encrypted` |
| join by public name | never reaches an encrypted group (`404`) |
| a channel | can never be encrypted |

The cap and the readiness check run inside the store transaction that adds the member, so every way into a group
is covered. The cap was 1,000 until the M4 measurement (key share after a leave too slow at 1,000); a group that
already has more members keeps them, and nobody new joins until it is below 500. A check constraint keeps public names off encrypted groups.

## Creating an encrypted group

`POST /groups` with `"encrypted": true`. The creator must be ready (`409 e2ee_not_ready`); `"mode": "channel"` with
`encrypted` is `422`. The group gets `encrypted_since` at creation and the system line `encryption_enabled` after
`group_created`.

## Switching an existing group

`GET /chats/{chat_id}/encryption/preview` (owner only for groups, `403` otherwise) answers `member_count`,
`not_ready_count`, `allowed` and, when not allowed, `reason`.

`POST /chats/{chat_id}/encryption` switches the group. Direct chats and groups share one switch function in
`internal/chats` (`encryptionEnabled`): it writes the system line and sends the change event.

| Situation | Answer |
|---|---|
| not a member | `404` |
| a member who is not the owner | `403` |
| the owner is not ready | `409 e2ee_not_ready` |
| a channel, or a group that was switched off before | `409 conflict` |
| a public name | `409 chat_public` |
| more than 500 members | `409 limit_reached` |
| allowed | `200`, the chat with `encrypted_since` |
| already encrypted | `200`, unchanged, nothing sent again |

On the switch, every member who is not ready:

- gets the realtime event `e2ee_setup_needed` (only their own sessions, no data);
- gets one push of kind `e2ee_setup_needed`, also when the group is muted. It follows the user's notification
  switch and previews setting: with previews it names the group and who switched; without previews it says only
  that a group turned on encryption. Web push uses its own topic (`e2ee-setup-<chat_id>`);
- is marked `participants.history_pending`, shown to that member as `Group.my_history_pending`.

## History requests

Members marked `history_pending` cannot read messages from before they were ready. When such a member becomes
ready (the upload or backup that completes the setup), the server sends `group_history_requested`
with `user_id` to the sessions of every owner and admin of those groups who is ready.

- `GET /groups/{chat_id}/history-requests` (owner and admins) lists the marked members who are ready now.
- After an app shared the room keys of older messages,
  `POST /groups/{chat_id}/history-requests/{user_id}/done` clears the mark once and sends `group_updated`; a second
  call, or a call for a member who is not ready, answers `409 conflict`. The server records who cleared the mark and
  when (`participants.history_done_by`, `history_done_at`).
- The server does not require a key bundle before `done`: an app may have no keys to share (no messages from the
  encrypted period on that device) or a bundle over the size limit, and then still closes the request. Only owners
  and admins can call it, the same people who decide what history to share.

`history_for_link_joins` (in `Group` and `PATCH /groups/{chat_id}`, owner and admins, off by default) tells apps
whether people who join by invite link should get the keys of older messages too. The server only stores it.

## Member ids

`GET /groups/{chat_id}/member-ids` (members only, `409` when the group is not encrypted now) answers all member ids,
sorted, for sharing room keys. It sends an `ETag`; `If-None-Match` with the same members answers `304`.

## Who brought a member in

`member_added` and `member_joined` lines carry `invited_by`: the adder, the manager whose invitation was accepted, or
the creator of the invite link. A `member_joined` line of a join through an invite link also carries
`joined_by_link: true`; it is absent for an accepted invitation. Apps use these to decide who shares keys with the new
member.

## Switching off

`POST /groups/{chat_id}/encryption/disable` (owner only) sets `encrypted_until`, writes `encryption_disabled`,
clears all history marks and sends `group_updated`. A group that was never encrypted answers `409`; switching off
again answers `200` unchanged.

After it, the group takes plain messages again: envelopes (also edits) answer `409 chat_not_encrypted`. Messages
between `encrypted_since` and `encrypted_until` stay envelopes. The group may get a public name and up to 10,000
members again, but it can never be encrypted again. Chat imports stay refused for any chat that was ever encrypted.

Encrypted reactions added before the switch stay listed on their messages. New encrypted reactions answer
`409 chat_not_encrypted`, also on messages from the encrypted period.
Key bundles uploaded before the switch stay downloadable until their 30-day purge
([e2ee-keys.md](e2ee-keys.md#key-bundles)).

## Cards

`PublicGroup.encrypted` is `true` on invite cards (`GET /invites/{token}`, `GET /public/invites/{token}`) of an
encrypted group, so apps can say that joining needs a finished setup.

## What the server keeps

For each encrypted group: `encrypted_since`, `encrypted_until`, `history_for_link_joins`, and per member the
`history_pending` mark until a manager answers the request, the group is switched off or the member leaves. The
`invited_by` id is part of the system line and lives as long as the message. Messages are envelopes the server
cannot read, as in encrypted direct chats.

| Data | Encrypted | Kept |
|---|---|---|
| Key bundle (`attachments`, `purpose = 'key_bundle'`): ciphertext object, size, uploader, recipient, group | the object, with a key the server never sees | 30 days; earlier when the uploader's or recipient's account or the group is deleted |
| To-device inbox per device (`e2ee_to_device`) | yes | until acknowledged, at most 30 days; at most 10,000 entries / 64 MiB, 200 from one other user |

Members of an encrypted group reach each other's keys and to-device inboxes (`docs/e2ee-keys.md`, "Who can see whom"), and see each other's device-list changes.

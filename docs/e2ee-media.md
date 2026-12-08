# Encrypted media

E2EE milestone 3. Photos, albums, videos, voice messages, audio files and other files in encrypted direct chats
([e2ee-chats.md](e2ee-chats.md)) are encrypted by the sending app. The server stores ciphertext only and never
reads, converts or measures these files.

## File format

Each file, thumbnail and smaller display copy is encrypted on its own in the Matrix `EncryptedFile` v2 format: a
random AES-256-CTR key, a 128-bit IV whose counter half is zero, and the SHA-256 of the ciphertext. The message
content inside the Megolm envelope carries `{url, key (JWK, A256CTR), iv, hashes: {sha256}, v: "v2"}` for each
file, where `url` is the attachment id. Apps check the SHA-256 before they decrypt. The content follows Matrix
(`msgtype` `m.image`, `m.video`, `m.audio`, `m.file`, or `io.messenger.album` with `items`; `body` is the caption;
`info.io.messenger.filename` the file name).

## Uploads

`POST /attachments` and `POST /upload-sessions` take `encrypted: true` with a declared `kind` (`image`, `video`,
`audio`, `voice`, `file`) and, for a thumbnail or display copy, `part` (`thumbnail`, `display`). Only
`purpose: message` can be encrypted. In the multipart form, send `encrypted`, `kind` and `part` before `file`: the
rate limit is chosen when the file starts.

| | Encrypted upload |
|---|---|
| Stored as | `application/octet-stream`, no file name; the multipart file name and content type are ignored |
| Processing | none: no type detection, HEIC conversion, decoding, metadata stripping, thumbnails, display copies, placeholders or media jobs |
| Size limit | that of the declared kind (images 20 MiB, audio and voice 25 MiB, video and files 100 MiB); a `thumbnail` at most 1 MiB |
| Rate limit | files as other uploads (60 a minute, burst 20); parts 120 a minute, burst 40 |
| Moderation | the `upload` restriction applies as to every upload |

`Attachment.encrypted` is `true` and `Attachment.part` names the part. `width`, `height`, `thumbnail_url`,
`display_url`, `placeholder`, `processing`, `duration_ms` and `waveform` are `null`, and `kind` is what the sender
declared.

## Sending

In an encrypted chat a `file` or `voice` message with `encrypted` takes `attachment_id` (one file) or
`attachment_ids` (an album of 2 to 10 files) and `attachment_parts` (at most 20 thumbnails and display copies),
over HTTP and in the WebSocket `message` event. Which part belongs to which file is only inside the ciphertext.

The server checks that every id is the sender's own encrypted `message` upload, not linked in another chat; that
files have no `part` and parts have one; that an album holds only declared images and videos; and that a voice
message is one declared `voice` or `audio` file. `content`, drawings and stickers stay refused with an envelope.

| Request | Answer |
|---|---|
| an envelope with a plain upload | `409 chat_encrypted` |
| an encrypted upload without an envelope (in a plain chat) | `409 chat_not_encrypted` |
| an encrypted upload already used in another encrypted chat, or any other broken rule | `422` |

The files are stored in the message's `attachment_id` and, when there is more than one upload, in its album list
in this order: files, then parts. `Message.attachments` shows them the same way, each part with its `part`. All of
them are linked to the message (`attachment_links`), so download access, delete for everyone, removal by moderation
and the clean-up of unused uploads work as for plain files.

The voice and video privacy setting of the recipient uses the declared kind. An app that declares a video as a
file gets past it, but the receiving app then offers the item only as a download and never plays it.

## Downloads and lists

`GET /attachments/{attachment_id}/content` serves an encrypted attachment as `application/octet-stream` with
`Content-Disposition: attachment` and range requests. `variant` is ignored, and the server never tries to make a
display copy of ciphertext. `GET /chats/{chat_id}/media` works from the declared kind and leaves parts out.
`worker media-backfill`, the media job queue and attachment refresh skip encrypted rows.

Push: the `content_type` of an encrypted media message comes from the declared kind of its files (`photo`, `video`,
`audio`, `file`, or `album` for more than one file; parts do not count), so the service worker can say "Photo" or
"Video" before or without decrypting. It never carries an image token for an encrypted message.

## Reported files

A report proves media messages with franking, as it proves text ([e2ee-chats.md](e2ee-chats.md#franking-reports)):

1. For a `file` or `voice` message the sender commits to the Matrix canonical JSON of the whole decrypted content:
   `franking_commitment = HMAC-SHA-256(franking key, canonical content)`. That covers the caption, file names,
   attachment ids, file keys, IVs and hashes.
2. The report sends `content` instead of `text` in the `franked` entry of such a message. The server
   canonicalizes it and checks the stamp and the commitment as for text, and that every file of the content is one
   of the message's encrypted files (not a part). Any failure answers `422` (field `franked`).
3. The report copy keeps the verified caption as `text` and the file names as `files`, with `verified: true`, for
   every message of the report.
4. Only the reported message's files are kept for moderators: one row per file (at most 10) in
   `content_report_files` with the declared kind, file name, the type the content names, the committed SHA-256 and
   the file key and IV wrapped with AES-256-GCM. The wrapping key is derived with HKDF-SHA-256 from the
   `E2EE_FRANKING_KEY` it was made with (label `messenger report file key v1`), and the attachment id is the
   associated data. The keys of the other messages are dropped at once. A plain file key is never stored or logged.
5. The worker reads each new file's ciphertext once (every 30 s, 20 files at a time) and compares its SHA-256 with
   the committed hash: `verified`, or `failed` when it differs or the file is gone. A failed file is never served.
6. While a row exists, the clean-up of unused uploads keeps the attachment, so deleting the message for everyone
   does not destroy the evidence.
7. The rows go when the reporter withdraws the report, when the moderation service releases them after its decision
   (`DELETE /internal/v1/content-reports/{report_id}/files`), and with the report at the 6-month purge. The
   attachment is then an ordinary upload again and is collected when nothing else uses it.

The moderation service reads them through the internal API ([internal-api.md](internal-api.md#reported-files)).
Rotating the franking key keeps old wraps readable as long as the old key stays in `E2EE_FRANKING_OLD_KEYS`.

## What the server keeps

For each encrypted file: the ciphertext, its size, the declared kind, the part, the uploader and the upload time.
For a reported media message, while the report is open: the wrapped key and IV, the committed hash, the file name
and type of each file of the reported message.

Rolling back migration 000076 drops the reported-file keys (`content_report_files`) and the `encrypted` and `part`
columns. Encrypted uploads then look like plain attachments: their empty file name becomes `file`, they stay
`application/octet-stream`, and their content is still ciphertext that no app can open. Roll back only on a database
that holds no encrypted media you want to keep.

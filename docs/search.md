# Message search (Elasticsearch)

`internal/search` keeps an Elasticsearch index of messages and answers searches with it. Elasticsearch never decides who sees what. Every query is limited to the caller's chats and leaves out what they deleted for themselves, and every hit is read from ScyllaDB again before it is shown, so an index that lags behind cannot show a deleted message.

## Endpoints

- `GET /search/messages?q=` searches every chat of the caller. Filters: `chat_id`, `sender_id`, `type` (`text`, `file`, `voice`), `from`, `to`.
- `GET /chats/{id}/messages/search?q=` searches one chat (`404` for a chat the caller is not in). In a channel it covers posts and comments; `in=posts` or `in=comments` narrows it. A comment hit carries `thread_root_id`, so the app opens the thread at it.
- Comments of channel posts are indexed with `thread_root_id` (mapping version 4: run `worker reindex` once after deploying it; until then comments are only indexed as they are written). `GET /search/messages` leaves comments out unless `include_comments=true`; `chat_kind=channel` keeps only the caller's channels. A rebuild walks every comment lane of a chat after its timeline.

Both answer a `MessageSearchPage`:
- **Order and paging:** newest first, paged with `search_after` on (creation time, message id). The cursor is opaque; one that is not ours is `400`.
- **Excerpt:** `highlight` is a plain-text excerpt in which the matched words are wrapped in U+E000 and U+E001 (private-use characters, never HTML).
- **Matching:** every word of the query must match (AND), as a whole word (folded, or stemmed in English, Russian or German) or, from 2 characters on, as the start of a word: `lore` finds `Lorem`. A dot, underscore or colon next to a letter splits words, so `eschbach` finds `https://www.eschbach.com`.
- **Full pages:** hits that the ScyllaDB check drops (deleted, hidden) are made up for from further results, up to 4 Elasticsearch queries per page. Only after that can a page be shorter than `limit` while `next_cursor` is set.
- **Limits:** queries are 2 to 256 characters, pages at most 100 hits. Searches are rate limited per user (60 per minute, bursts of 20). Elasticsearch being away is `503`.

## Index

- **Alias and indices:** writes and searches go through the alias `messages` (`SEARCH_ALIAS`). Behind it stands one index at a time: `messages-v1` at first, then `messages-v<n>-<unix time>` for each rebuild.
- **Setup:** the worker installs the index template on start and creates `messages-v1` behind the alias when there is none. It starts the search consumers only after that, retrying while Elasticsearch is away; the other consumers keep running, and the entries wait in the streams.
- **Writes require the alias** (`require_alias`), so a missing alias is an error, never an index that Elasticsearch would create by itself with a guessed mapping.
- **Fields:**

| Field | Type |
|---|---|
| `message_id` | `keyword` (also the document id) |
| `chat_id`, `sender_id`, `type` | `keyword` |
| `content` | `text` (folded: lower case, accents removed, URLs split into parts), with `content.en`, `content.ru` and `content.de` (English, Russian and German stemming) and `content.prefix` (edge n-grams of 2 to 20 characters; the query side cuts words to 20) |
| `file_name` | `text` (folded), `file_name.prefix` (as `content.prefix`) and `file_name.raw` (`keyword`) |
| `hidden_for` | `keyword` array: users who deleted the message for themselves |
| `created_at` | `date` |

The mapping is strict, with 1 shard and `SEARCH_REPLICAS` replicas (1 by default; the dev stack, a single node, uses 0). Its version (`MappingVersion` in `internal/search/index.go`, now 4) is stored in `_meta.mapping_version` of the template and of each index. The worker installs the newest template on start, but an existing index keeps its mapping: the worker logs a warning when the index behind the alias is older, and `worker reindex` builds a new index with the new mapping. Searches keep working on the older index meanwhile, without what the newer mapping adds.

## Keeping it current

The worker's consumer group `search-indexer` reads `events:messages` and `events:chats` ([events.md](events.md)):

- **`message.created`, `message.edited`:** the message is read from ScyllaDB and written (an upsert that keeps `hidden_for`). A message that is gone or deleted is removed instead.
- **`message.deleted`:** the document is removed.
- **`message.hidden`** (deleted for one user): the user is added to `hidden_for`. If the document is not there yet, a stub holding only `hidden_for` is written, which the created event then fills.
- **`chat.deleted`:** the chat's documents are removed (`_delete_by_query`).
- **`chat.encryption_enabled`** (internal, emitted by the switch of a direct chat or a group, [e2ee-chats.md](e2ee-chats.md#search)): the chat's documents are removed, and once more after the grace period (`scylla.DeleteGracePeriod`, the entry is retried later) for plain messages whose index write was in flight. The chat's plain history must not stay searchable once its members expect privacy.
- **`chat.history_cleared`:** the chat's documents up to the bound are removed, also when every member cleared the history for themselves ([chats.md](chats.md#pins-and-reading)).

**Encrypted chats backfill:** at start the worker drops the documents of every chat with `encrypted_since` once (500 chats per page), for chats that switched before the event existed. The Redis key `search:encrypted-dropped:v1` (no expiry) marks it done; a failed run leaves it unset, so the next start tries again.

Changes are searchable within about a second (the index refresh interval). Messages hidden as "not delivered" are not in `hidden_for`; the ScyllaDB check at query time leaves them out. A stub left by a hide whose message is gone has no `chat_id` and matches no search.

**Reconciliation:** every `SEARCH_RECONCILE_EVERY` (1 h) the worker writes again the messages created in the last `SEARCH_RECONCILE_WINDOW` (2 h), for every chat with a message in that window. This finds messages whose created event the stream lost (Redis away for a moment, entries trimmed before they were indexed). It does not repair lost edits, deletions or hides of older messages, but:
- the ScyllaDB check at query time keeps deleted and hidden messages out of the results;
- an excerpt that no longer matches the stored text is dropped;
- a rebuild repairs them.

It merges `hidden_for` instead of replacing it, so it cannot undo a hide that the stream applied meanwhile.

## Rebuilding

`worker reindex` (the same image: `/app/worker reindex`) rebuilds the index from ScyllaDB without downtime:

1. It creates the new index with the alias `messages-rebuild` on it. Every indexer writes through that alias as well as through `messages` (they look for it every 10 s, and the copy waits 15 s first), so edits, deletions and hides during the rebuild reach the new index too.
2. It writes every chat's messages into the new index, with `hidden_for` from the deleted-for-me markers, merged with what the stream wrote meanwhile.
3. It switches `messages` to the new index in one step, drops `messages-rebuild` and deletes the old index.

Searches use the old index until the switch. The rebuild alias is also the lock: a second rebuild refuses to start while it exists. A failed rebuild deletes its index. Run it after a mapping change or a Go data restore that requires rebuilding search. The one-time v1 migration is complete and its importer is retired.

## Security

Elasticsearch is reachable only from the API and the worker, never from clients. In production:
- use TLS (`https://` in `ELASTICSEARCH_URL`);
- connect as a dedicated user whose role grants:
  - on the indices `messages*`: `create_index`, `write`, `read`, `delete_index`, `manage` (aliases);
  - on the cluster: `manage_index_templates`, `monitor`.

  Elasticsearch has no narrower privilege for templates and aliases.

The dev stack and CI run without security.

## Deviation from #52

The code talks to Elasticsearch over plain HTTP with JSON (`internal/store/elastic`), as the readiness probe already did, rather than with `go-elasticsearch`. The handful of APIs it uses (index template, alias, update, bulk, search) do not justify the dependency.

User search stays in PostgreSQL (`pg_trgm`, [accounts.md](accounts.md)), which #52 allows.

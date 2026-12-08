# Changelog

## [1.56.0](https://github.com/myronsi/messenger-back/compare/v1.55.0...v1.56.0) (2026-12-08)


### Features

* **auth:** AUTH_STRONG_FACTOR_AGE for CI and e2e stacks (L136 follow-up) ([#351](https://github.com/myronsi/messenger-back/issues/351)) ([7973952](https://github.com/myronsi/messenger-back/commit/79739529bc90a59a7d8b0312a5bc3c43607f1ce5))
* **contentreports:** byte ranges on the internal report file stream (L39) ([#342](https://github.com/myronsi/messenger-back/issues/342)) ([2fdfdf3](https://github.com/myronsi/messenger-back/commit/2fdfdf325989541fd91d1769dd546405dd193926))
* **e2ee:** compare-and-swap on account data with ETag and If-Match (L116, alpha.92) ([#350](https://github.com/myronsi/messenger-back/issues/350)) ([a558bfa](https://github.com/myronsi/messenger-back/commit/a558bfa32da8dd8a2c99b7fcd2f72b079973c236))
* **e2ee:** identity reset needs two-factor or the recovery key (L136, alpha.90) ([#345](https://github.com/myronsi/messenger-back/issues/345)) ([bfedc64](https://github.com/myronsi/messenger-back/commit/bfedc6435e2e79acbc9ddb923ce82efceb932283))
* **personal:** sync the link-preview setting across devices (L108, alpha.91) ([#346](https://github.com/myronsi/messenger-back/issues/346)) ([b87c970](https://github.com/myronsi/messenger-back/commit/b87c9704116c9c5c4ead43d908e3c3210855993d))


### Bug Fixes

* **e2ee:** close store, seed and test later-list rows (L16 L40 L59 L102 L103 L104 L134 L154) ([#349](https://github.com/myronsi/messenger-back/issues/349)) ([3df2648](https://github.com/myronsi/messenger-back/commit/3df264871f6a6cbf30b54cf0cc68f9fb1230a3cb))

## [1.55.0](https://github.com/myronsi/messenger-back/compare/v1.54.1...v1.55.0) (2026-12-07)


### Features

* **e2ee:** encrypted stickers only in the envelope, packs by id and slug (U5, alpha.88) ([#339](https://github.com/myronsi/messenger-back/issues/339)) ([2e80723](https://github.com/myronsi/messenger-back/commit/2e807230ad78cdf38065df17ddfa91f01f7577fe))

## [1.54.1](https://github.com/myronsi/messenger-back/compare/v1.54.0...v1.54.1) (2026-12-06)


### Performance Improvements

* **e2ee:** about 27 % less CPU per to-device share (M4 round 2) ([#336](https://github.com/myronsi/messenger-back/issues/336)) ([ca01cc7](https://github.com/myronsi/messenger-back/commit/ca01cc7ae3608eafa4de33b834cb139ee8d75b50))

## [1.54.0](https://github.com/myronsi/messenger-back/compare/v1.53.0...v1.54.0) (2026-12-06)


### Features

* **requests:** franking commitment on encrypted requests and a live event when the first message is attached (L131, L123) ([#330](https://github.com/myronsi/messenger-back/issues/330)) ([6b16137](https://github.com/myronsi/messenger-back/commit/6b161373c32de2b6cdfd5ea24d18f25b674ae73d))


### Bug Fixes

* **config:** require E2EE_FRANKING_KEY in production and set AUTH_MAX_SESSIONS=20 in the example (D14) ([#332](https://github.com/myronsi/messenger-back/issues/332)) ([f028e7b](https://github.com/myronsi/messenger-back/commit/f028e7bca3e6f00518b13fff86b06c10444bb585))
* **contentreports:** verify franked content of every sealed kind (G11, alpha.86) ([#333](https://github.com/myronsi/messenger-back/issues/333)) ([cdb630e](https://github.com/myronsi/messenger-back/commit/cdb630e739daf2b1c29ae87e99350553995e3636))
* **privacy:** delete-for-me by both purges the chat, account deletion removes open upload chunks, pin reported files (D14) ([#334](https://github.com/myronsi/messenger-back/issues/334)) ([15b4b0f](https://github.com/myronsi/messenger-back/commit/15b4b0f9ee1fa6b0af9b560416ab00cd84fc97f4))


### Performance Improvements

* **e2ee:** parallel PUT /to-device without whole-table inbox counts or one publish per device (M4) ([#335](https://github.com/myronsi/messenger-back/issues/335)) ([323ce62](https://github.com/myronsi/messenger-back/commit/323ce6224fe5808a17af4857d2cc55e9ce4d961f))

## [1.53.0](https://github.com/myronsi/messenger-back/compare/v1.52.0...v1.53.0) (2026-12-06)


### Features

* **auth,e2ee:** open the re-auth grant at signup and sign-in (S1, S4, alpha.84) ([#329](https://github.com/myronsi/messenger-back/issues/329)) ([98002ce](https://github.com/myronsi/messenger-back/commit/98002ce3e5e9f88132d5cde317cb7c002bb572a0))
* **e2ee:** accept gzip request bodies on PUT /e2ee/to-device ([#325](https://github.com/myronsi/messenger-back/issues/325)) ([06395ea](https://github.com/myronsi/messenger-back/commit/06395ea70cf092fe0ba2272f3f4ed63a0b4eb74b))
* **e2ee:** cap encrypted groups at 500 members (B15) ([#323](https://github.com/myronsi/messenger-back/issues/323)) ([c421aa5](https://github.com/myronsi/messenger-back/commit/c421aa54dfd83f50f1d222837322e3b541dedf33))


### Bug Fixes

* **e2ee:** claim one-time and fallback keys set-based (B16) ([#327](https://github.com/myronsi/messenger-back/issues/327)) ([c3a6a96](https://github.com/myronsi/messenger-back/commit/c3a6a96c69b4c28a347ab029ffc9ad69d12ae549))
* **imports:** accept encrypted import uploads (B11 bug), header message id and import_id on upload sessions (L124, L125) ([#326](https://github.com/myronsi/messenger-back/issues/326)) ([e0e72c9](https://github.com/myronsi/messenger-back/commit/e0e72c98d98fdf6ac824af5f066c5b7125fa99b9))

## [1.52.0](https://github.com/myronsi/messenger-back/compare/v1.51.0...v1.52.0) (2026-12-06)


### Features

* **e2ee:** encrypted new chats, Saved Messages, requests and imports (B11) ([#316](https://github.com/myronsi/messenger-back/issues/316)) ([e173e75](https://github.com/myronsi/messenger-back/commit/e173e75bddfb7df1bfa0f06fc8076021067fc7e5))
* **e2ee:** old history clear, search clean-up, emergency stop and server pin (milestone 6, B12) ([#320](https://github.com/myronsi/messenger-back/issues/320)) ([771c7a6](https://github.com/myronsi/messenger-back/commit/771c7a6c2df95372d69ea645d9eb2e5a408d4631))
* **e2ee:** report a pending message request (B14) ([#322](https://github.com/myronsi/messenger-back/issues/322)) ([ef11a46](https://github.com/myronsi/messenger-back/commit/ef11a46711ea64a66c7ea8f4318fbd06d2afd16e))
* **groups:** mark link joins on member_joined (alpha.79, B13) ([#321](https://github.com/myronsi/messenger-back/issues/321)) ([ccb0a50](https://github.com/myronsi/messenger-back/commit/ccb0a5059cdce4ce04aec18fdaecece785c9f7d1))


### Bug Fixes

* **api:** keep the fields of oneOf WebSocket events in ws-events.d.ts ([#318](https://github.com/myronsi/messenger-back/issues/318)) ([4fb1da8](https://github.com/myronsi/messenger-back/commit/4fb1da8ac23d395bb8759458a0ffbf6076d4406d))

## [1.51.0](https://github.com/myronsi/messenger-back/compare/v1.50.0...v1.51.0) (2026-12-05)


### Features

* **e2ee:** sealed polls in encrypted chats (milestone 5, B10) ([#314](https://github.com/myronsi/messenger-back/issues/314)) ([cfb6cca](https://github.com/myronsi/messenger-back/commit/cfb6cca9ea4cc4b6fa3448d414413d37e2ccdfaf))

## [1.50.0](https://github.com/myronsi/messenger-back/compare/v1.49.0...v1.50.0) (2026-12-05)


### Features

* **e2ee:** encrypted groups (milestone 4, B7) ([#310](https://github.com/myronsi/messenger-back/issues/310)) ([b8e5161](https://github.com/myronsi/messenger-back/commit/b8e516191b40ce6169897373f6b72971ad23824a))
* **e2ee:** encrypted reactions, stickers and app forwards; L13-L15 (milestone 4, B9) ([#313](https://github.com/myronsi/messenger-back/issues/313)) ([08c0027](https://github.com/myronsi/messenger-back/commit/08c00274eda61993f29ce030e0651471e76e98d1))
* **e2ee:** key server for encrypted groups and key bundles (milestone 4, B8) ([#312](https://github.com/myronsi/messenger-back/issues/312)) ([cc4fb70](https://github.com/myronsi/messenger-back/commit/cc4fb7065ea62090a3c8b708ec1cd488b2263fa4))

## [1.49.0](https://github.com/myronsi/messenger-back/compare/v1.48.0...v1.49.0) (2026-12-05)


### Features

* **e2ee:** encrypted media in encrypted chats and reported files (B5) ([#309](https://github.com/myronsi/messenger-back/issues/309)) ([ab0bc27](https://github.com/myronsi/messenger-back/commit/ab0bc2760197cc31351f6cef11f02656fe96c23d))
* **e2ee:** text-free push and franked reports (milestone 2, B4) ([#307](https://github.com/myronsi/messenger-back/issues/307)) ([8e63581](https://github.com/myronsi/messenger-back/commit/8e635811a17fa3e4d77aedb6be8c9702d1bca2d8))

## [1.48.0](https://github.com/myronsi/messenger-back/compare/v1.47.1...v1.48.0) (2026-12-05)


### Features

* **e2ee:** encrypted direct chats (milestone 2, B3) ([#305](https://github.com/myronsi/messenger-back/issues/305)) ([16f763c](https://github.com/myronsi/messenger-back/commit/16f763c908ea65577ee27efdf99b0cef4f0836fe))

## [1.47.1](https://github.com/myronsi/messenger-back/compare/v1.47.0...v1.47.1) (2026-12-05)


### Bug Fixes

* **auth,e2ee:** keep the lowest one-time key ids over the cap, one limit event per QR request ([#304](https://github.com/myronsi/messenger-back/issues/304)) ([bab5373](https://github.com/myronsi/messenger-back/commit/bab53731fc6cb6a2fcb1c694f32afcc128449df1))
* **auth,e2ee:** session cap follow-ups and one-time key cap (alpha.69) ([#302](https://github.com/myronsi/messenger-back/issues/302)) ([8de003e](https://github.com/myronsi/messenger-back/commit/8de003e3057c0143a0635b9e406bb553c9958ac9))

## [1.47.0](https://github.com/myronsi/messenger-back/compare/v1.46.1...v1.47.0) (2026-12-05)


### Features

* **auth:** re-auth grant, recovery keys made on the device, optional session cap (alpha.68) ([#300](https://github.com/myronsi/messenger-back/issues/300)) ([fd9d9e3](https://github.com/myronsi/messenger-back/commit/fd9d9e3b94f67f117cd197b2bd070754c66545f2))

## [1.46.1](https://github.com/myronsi/messenger-back/compare/v1.46.0...v1.46.1) (2026-12-05)


### Bug Fixes

* **e2ee:** commit-ordered positions, blocks, quotas and paging from review ([#298](https://github.com/myronsi/messenger-back/issues/298)) ([a12bd11](https://github.com/myronsi/messenger-back/commit/a12bd11108bb953d5df81af5ecd51da7a53fe1f7))

## [1.46.0](https://github.com/myronsi/messenger-back/compare/v1.45.0...v1.46.0) (2026-12-04)


### Features

* **e2ee:** key server for device keys, cross-signing, to-device and backup ([#296](https://github.com/myronsi/messenger-back/issues/296)) ([6a93c2c](https://github.com/myronsi/messenger-back/commit/6a93c2c30827eadf256d894757a61ab4079f3449))

## [1.45.0](https://github.com/myronsi/messenger-back/compare/v1.44.0...v1.45.0) (2026-12-03)


### Features

* **channels:** category and tags for public channels ([#289](https://github.com/myronsi/messenger-back/issues/289)) ([fde3f25](https://github.com/myronsi/messenger-back/commit/fde3f25b1732824b10e045f177377275f88f288e))
* **channels:** poll votes as batched counts ([#294](https://github.com/myronsi/messenger-back/issues/294)) ([bebfd3f](https://github.com/myronsi/messenger-back/commit/bebfd3f02d7223e59ea318e4123a14153fb98a02))
* **channels:** read a public channel before subscribing ([#292](https://github.com/myronsi/messenger-back/issues/292)) ([6765dd0](https://github.com/myronsi/messenger-back/commit/6765dd03577c3a8d64b1c9fe2b9a95814ab57672))
* **channels:** sensitive and recommendable channel settings ([#290](https://github.com/myronsi/messenger-back/issues/290)) ([fdd83ff](https://github.com/myronsi/messenger-back/commit/fdd83ff201aefd334a39143bc30cf46d8420056c))
* **channels:** signed posts ([#291](https://github.com/myronsi/messenger-back/issues/291)) ([782503f](https://github.com/myronsi/messenger-back/commit/782503f53735d532085e4c86c16bc5dfe59bec7e))
* **channels:** staff actions on whole channels ([#293](https://github.com/myronsi/messenger-back/issues/293)) ([9751a50](https://github.com/myronsi/messenger-back/commit/9751a504802c54e2810cbfc4809c8a3077f31bc1))

## [1.44.0](https://github.com/myronsi/messenger-back/compare/v1.43.0...v1.44.0) (2026-12-01)


### Features

* **channels:** built-in comments on channel posts ([#286](https://github.com/myronsi/messenger-back/issues/286)) ([5950d50](https://github.com/myronsi/messenger-back/commit/5950d5014d6ea9d35a398058bbbe0f87ac2de314))

## [1.43.0](https://github.com/myronsi/messenger-back/compare/v1.42.0...v1.43.0) (2026-11-29)


### Features

* **channels:** view counts and reaction counts without names ([#284](https://github.com/myronsi/messenger-back/issues/284)) ([e93aad6](https://github.com/myronsi/messenger-back/commit/e93aad607e1a590c927699f55ebf36594ae15f56))

## [1.42.0](https://github.com/myronsi/messenger-back/compare/v1.41.0...v1.42.0) (2026-11-29)


### Features

* **chats:** channels, a group mode where only the owner and admins post ([#280](https://github.com/myronsi/messenger-back/issues/280)) ([5f1bbc0](https://github.com/myronsi/messenger-back/commit/5f1bbc011684d587c420f46c676798686ea8ce89))


### Performance Improvements

* **channels:** render a channel post once and send it only to online subscribers ([#282](https://github.com/myronsi/messenger-back/issues/282)) ([4f70457](https://github.com/myronsi/messenger-back/commit/4f70457b88b6f424c3d466e097aef2c50488c156))

## [1.41.0](https://github.com/myronsi/messenger-back/compare/v1.40.5...v1.41.0) (2026-11-28)


### Features

* **ops:** optional pprof listener for the API and the worker ([#278](https://github.com/myronsi/messenger-back/issues/278)) ([47992ad](https://github.com/myronsi/messenger-back/commit/47992adff8e7a3cf3a9f92b3126a7360aec77de0))


### Bug Fixes

* **httpapi:** cancelled requests count as 499, not as server errors ([#277](https://github.com/myronsi/messenger-back/issues/277)) ([305c99e](https://github.com/myronsi/messenger-back/commit/305c99e96f0dc79b43b7cf7e0f6c3037d602995b))


### Performance Improvements

* **media:** cheaper import sticker jobs ([#276](https://github.com/myronsi/messenger-back/issues/276)) ([a84a9ce](https://github.com/myronsi/messenger-back/commit/a84a9ceb72e207fa214a379a5e03a1d8b30f6055))

## [1.40.5](https://github.com/myronsi/messenger-back/compare/v1.40.4...v1.40.5) (2026-11-27)


### Performance Improvements

* **media:** finish every imported sticker in the worker and never cache unfinished files ([#274](https://github.com/myronsi/messenger-back/issues/274)) ([064c6f7](https://github.com/myronsi/messenger-back/commit/064c6f70e50abe5b88aeabbf89ac05a7864c8e66))

## [1.40.4](https://github.com/myronsi/messenger-back/compare/v1.40.3...v1.40.4) (2026-11-27)


### Performance Improvements

* **media:** raise the import upload rate to 1,200 per minute ([#273](https://github.com/myronsi/messenger-back/issues/273)) ([28969da](https://github.com/myronsi/messenger-back/commit/28969da55e55dab42bfc94f6fe250490fb9f415a))
* **media:** store imported 512x512 WebP stickers at once and make their variants in the worker ([#271](https://github.com/myronsi/messenger-back/issues/271)) ([343a58e](https://github.com/myronsi/messenger-back/commit/343a58e77623efe69b443247f08f9480f96c2d1b))

## [1.40.3](https://github.com/myronsi/messenger-back/compare/v1.40.2...v1.40.3) (2026-11-27)


### Bug Fixes

* **imports:** imported history never counts as unread ([#268](https://github.com/myronsi/messenger-back/issues/268)) ([2a31ae6](https://github.com/myronsi/messenger-back/commit/2a31ae67efaa45ea250980b7c7165ce012a114a6))


### Performance Improvements

* **media:** take import_id as a query parameter so the rate applies before the body ([#269](https://github.com/myronsi/messenger-back/issues/269)) ([bec6ef3](https://github.com/myronsi/messenger-back/commit/bec6ef3e14d8303e5fca7f0cd1d186332710c021))

## [1.40.2](https://github.com/myronsi/messenger-back/compare/v1.40.1...v1.40.2) (2026-11-27)


### Bug Fixes

* **imports:** hide a running import from other members until it finishes ([#265](https://github.com/myronsi/messenger-back/issues/265)) ([2ef82e9](https://github.com/myronsi/messenger-back/commit/2ef82e92fbf3d92f7fb7ae3be918dea1d531ab67))


### Performance Improvements

* **media:** import uploads get their own rate and defer the image work ([#267](https://github.com/myronsi/messenger-back/issues/267)) ([093858e](https://github.com/myronsi/messenger-back/commit/093858e5f971f59b78395bb2f7c9c504142ff1c3))

## [1.40.1](https://github.com/myronsi/messenger-back/compare/v1.40.0...v1.40.1) (2026-11-27)


### Bug Fixes

* **media:** free idle upload sessions when a user reaches the open-upload cap ([#263](https://github.com/myronsi/messenger-back/issues/263)) ([6aaab9e](https://github.com/myronsi/messenger-back/commit/6aaab9e6d7442c17401a3059ba6871628d1e5d2d))

## [1.40.0](https://github.com/myronsi/messenger-back/compare/v1.39.0...v1.40.0) (2026-11-27)


### Features

* **imports:** one running import per user, remove imports idle for 24 h ([#261](https://github.com/myronsi/messenger-back/issues/261)) ([a7a8470](https://github.com/myronsi/messenger-back/commit/a7a8470b63314996569387a8828bc0290bee5c91))

## [1.39.0](https://github.com/myronsi/messenger-back/compare/v1.38.0...v1.39.0) (2026-11-27)


### Features

* **imports:** import stickers as real sticker messages ([#260](https://github.com/myronsi/messenger-back/issues/260)) ([ea40ba3](https://github.com/myronsi/messenger-back/commit/ea40ba3a6f358f6cf3497aa84570a67e467c4a56))
* **stickers:** make animated stickers from animated WebP ([#257](https://github.com/myronsi/messenger-back/issues/257)) ([e746d89](https://github.com/myronsi/messenger-back/commit/e746d892bae193dda38af5c7c669d904921fee75))


### Bug Fixes

* **imports:** allow 500,000 messages in the database too ([#259](https://github.com/myronsi/messenger-back/issues/259)) ([20bfa5f](https://github.com/myronsi/messenger-back/commit/20bfa5fc56d77b9838af7a4eca25d31520621817))

## [1.38.0](https://github.com/myronsi/messenger-back/compare/v1.37.0...v1.38.0) (2026-11-26)


### Features

* **personalization:** synced appearance, chat backgrounds and playlists ([#255](https://github.com/myronsi/messenger-back/issues/255)) ([5624c3a](https://github.com/myronsi/messenger-back/commit/5624c3a0af599bc694789b8554aa2047c500cca3))

## [1.37.0](https://github.com/myronsi/messenger-back/compare/v1.37.0-alpha.1...v1.37.0) (2026-11-26)


### Miscellaneous Chores

* release 1.37.0 ([#253](https://github.com/myronsi/messenger-back/issues/253)) ([b6965a4](https://github.com/myronsi/messenger-back/commit/b6965a4795c6a8880cfb072e8ccd6e40903394c3))

## [1.37.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.36.0-alpha.1...v1.37.0-alpha.1) (2026-11-26)


### Features

* **calls:** camera and screen sharing behind feature flags ([#250](https://github.com/myronsi/messenger-back/issues/250)) ([e4904e6](https://github.com/myronsi/messenger-back/commit/e4904e6513ab647773cf1d0e0e24f401ade1440e))


### Bug Fixes

* **imports:** animated WebP stickers and imports of up to 500,000 messages ([#252](https://github.com/myronsi/messenger-back/issues/252)) ([ff55cba](https://github.com/myronsi/messenger-back/commit/ff55cba324df82100652b96609cbc67248240810))

## [1.36.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.35.0-alpha.1...v1.36.0-alpha.1) (2026-11-25)


### Features

* **imports:** import chat histories from Telegram and WhatsApp ([#245](https://github.com/myronsi/messenger-back/issues/245)) ([78253c7](https://github.com/myronsi/messenger-back/commit/78253c76bd4d1f5b3093d5afba7d86d94ba41d63))
* **messages:** polls, contacts, locations, video stickers and group system lines ([#248](https://github.com/myronsi/messenger-back/issues/248)) ([5207e85](https://github.com/myronsi/messenger-back/commit/5207e859018cd8148de06e7d45dbf6795c104e1a))


### Bug Fixes

* **messages:** fill read_by in group chat history ([#247](https://github.com/myronsi/messenger-back/issues/247)) ([2f9bf9b](https://github.com/myronsi/messenger-back/commit/2f9bf9bdaf2680fa184a87c8230942fb9df6795c))

## [1.35.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.34.1-alpha.1...v1.35.0-alpha.1) (2026-11-24)


### Features

* **deploy:** optional Prometheus, node-exporter and Grafana with a Messenger dashboard ([#243](https://github.com/myronsi/messenger-back/issues/243)) ([18c8e30](https://github.com/myronsi/messenger-back/commit/18c8e3068587e77a0cb05c00cceaa8b0082c1801))
* **observability:** metrics for WebSocket events, fan-out, store operations, the pool and streams ([#242](https://github.com/myronsi/messenger-back/issues/242)) ([4756b96](https://github.com/myronsi/messenger-back/commit/4756b96eb6adfc53c34d8f05c631d072354d641f))

## [1.34.1-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.34.0-alpha.1...v1.34.1-alpha.1) (2026-11-24)


### Bug Fixes

* **redis:** fill the members cache in chunks so large groups keep working ([#239](https://github.com/myronsi/messenger-back/issues/239)) ([a22c38c](https://github.com/myronsi/messenger-back/commit/a22c38c61739b348575cd8faa8c2160bd9423f4d))

## [1.34.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.33.0-alpha.1...v1.34.0-alpha.1) (2026-11-23)


### Features

* **search:** filter message search by attachment kind and links ([#235](https://github.com/myronsi/messenger-back/issues/235)) ([1144c26](https://github.com/myronsi/messenger-back/commit/1144c26ee276869608d219fa01da41f861c6b42e))
* **sync:** change log for offline clients and per-session storage keys ([#233](https://github.com/myronsi/messenger-back/issues/233)) ([fbbb4f9](https://github.com/myronsi/messenger-back/commit/fbbb4f9a77f73cf13b32c564381961e271fa9cc6))


### Bug Fixes

* resolve SonarCloud findings and a timing race in call tests ([#236](https://github.com/myronsi/messenger-back/issues/236)) ([e4268a9](https://github.com/myronsi/messenger-back/commit/e4268a91662520a5f103535b68bd364aa973c8d7))

## [1.33.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.32.0-alpha.1...v1.33.0-alpha.1) (2026-11-22)


### Features

* **auth:** bind sessions to a device key ([#231](https://github.com/myronsi/messenger-back/issues/231)) ([c0d65d2](https://github.com/myronsi/messenger-back/commit/c0d65d25dcf3d1317aad13098b028436e247c139))

## [1.32.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.31.0-alpha.1...v1.32.0-alpha.1) (2026-11-21)


### Features

* **pins:** pin messages for yourself or for everyone ([#229](https://github.com/myronsi/messenger-back/issues/229)) ([7dffcf9](https://github.com/myronsi/messenger-back/commit/7dffcf9aac3a5f8409bb89d7e61d929c61ab89c5))

## [1.31.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.30.0-alpha.1...v1.31.0-alpha.1) (2026-11-20)


### Features

* **sharing:** profile and group links, public cards and mentions ([#227](https://github.com/myronsi/messenger-back/issues/227)) ([606f26a](https://github.com/myronsi/messenger-back/commit/606f26a7e1789f3b057ee20a8cbcbd1e16b00d09))

## [1.30.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.29.1-alpha.1...v1.30.0-alpha.1) (2026-11-20)


### Features

* **notifications:** pictures for photos, videos, stickers and custom emoji ([#225](https://github.com/myronsi/messenger-back/issues/225)) ([459ddae](https://github.com/myronsi/messenger-back/commit/459ddaef06a10aec81e395bc33ca018243152d16))

## [1.29.1-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.29.0-alpha.1...v1.29.1-alpha.1) (2026-11-20)


### Bug Fixes

* **notifications:** reliable delivery, group context and birthday fixes ([#223](https://github.com/myronsi/messenger-back/issues/223)) ([323f29d](https://github.com/myronsi/messenger-back/commit/323f29decf44079735f4988020a6bcf60c295f86))

## [1.29.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.28.0-alpha.1...v1.29.0-alpha.1) (2026-11-19)


### Features

* **accounts:** delete accounts nobody used for 1 year ([#219](https://github.com/myronsi/messenger-back/issues/219)) ([6269023](https://github.com/myronsi/messenger-back/commit/62690232dba08d865f130fe23fbed4ca02a08302))
* **auth:** record terms acceptance and age confirmation at sign-up ([#220](https://github.com/myronsi/messenger-back/issues/220)) ([f8d8843](https://github.com/myronsi/messenger-back/commit/f8d8843a8cce6e31051f3d0378adebbfce9aad0d))

## [1.28.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.27.0-alpha.1...v1.28.0-alpha.1) (2026-11-19)


### Features

* **internal:** usage figures for the moderation statistics ([#214](https://github.com/myronsi/messenger-back/issues/214)) ([04f0692](https://github.com/myronsi/messenger-back/commit/04f0692f006087023f94df6b67db0cf8461788f2))
* **moderation:** let users ask for a review by a person ([#211](https://github.com/myronsi/messenger-back/issues/211)) ([720b5f8](https://github.com/myronsi/messenger-back/commit/720b5f8f63ca455a36e46696837420a2bc6a89e6))
* **moderation:** report messages and groups, remove messages by moderation ([#212](https://github.com/myronsi/messenger-back/issues/212)) ([b69ee78](https://github.com/myronsi/messenger-back/commit/b69ee78affc162923a03b46c2506c6125e283ffa))

## [1.27.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.26.0-alpha.1...v1.27.0-alpha.1) (2026-11-19)


### Features

* **moderation:** staff decisions, reporter outcomes and internal actions ([#213](https://github.com/myronsi/messenger-back/issues/213)) ([b1bd733](https://github.com/myronsi/messenger-back/commit/b1bd7336fe3dfccffc5485f25a211515290b1844))
* **stats:** count sent messages per day ([#209](https://github.com/myronsi/messenger-back/issues/209)) ([ddb18c4](https://github.com/myronsi/messenger-back/commit/ddb18c4d1bb47580aabf316d32be328d5fb72d1c))

## [1.26.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.25.0-alpha.1...v1.26.0-alpha.1) (2026-11-19)


### Features

* **internal:** internal listener for operator services ([#210](https://github.com/myronsi/messenger-back/issues/210)) ([8888842](https://github.com/myronsi/messenger-back/commit/888884200d33c4328416e7aa8a6ecd037d1bdabb))

## [1.25.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.24.0-alpha.1...v1.25.0-alpha.1) (2026-11-18)


### Features

* **moderation:** user reports and automatic account status ([#206](https://github.com/myronsi/messenger-back/issues/206)) ([7a339e1](https://github.com/myronsi/messenger-back/commit/7a339e1b90762a9846fade45511dbece35bca08c))

## [1.24.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.23.0-alpha.1...v1.24.0-alpha.1) (2026-11-18)


### Features

* **privacy:** who may send me voice and video, link to my account in forwards ([#205](https://github.com/myronsi/messenger-back/issues/205)) ([a2b6f69](https://github.com/myronsi/messenger-back/commit/a2b6f691e2f26c28ee1db34735bac807d8a00c6b))

## [1.23.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.22.0-alpha.1...v1.23.0-alpha.1) (2026-11-18)


### Features

* **chats:** Requests folder for direct chats from strangers ([#203](https://github.com/myronsi/messenger-back/issues/203)) ([97c6532](https://github.com/myronsi/messenger-back/commit/97c6532cdc6d73bbd1164364818eb51e55b1b589))

## [1.22.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.21.0-alpha.1...v1.22.0-alpha.1) (2026-11-18)


### Features

* **privacy:** group adds no longer make contacts, who can call me, direct messages from nobody ([#201](https://github.com/myronsi/messenger-back/issues/201)) ([297830a](https://github.com/myronsi/messenger-back/commit/297830ae8fa86ed1bd18f8ce0dc3b46aaf99733e))

## [1.21.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.20.0-alpha.1...v1.21.0-alpha.1) (2026-11-18)


### Features

* **media:** optimize images, video, audio, stickers and emoji; stream and resume uploads ([#199](https://github.com/myronsi/messenger-back/issues/199)) ([7e999e7](https://github.com/myronsi/messenger-back/commit/7e999e72f15a66f311d724cddf6204dbf61a1292))

## [1.20.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.19.0-alpha.1...v1.20.0-alpha.1) (2026-11-16)


### Features

* **emoji:** custom emoji packs, group emoji and emoji tokens ([#195](https://github.com/myronsi/messenger-back/issues/195)) ([d0d9b81](https://github.com/myronsi/messenger-back/commit/d0d9b81d760c7252fad5d2dadbecfd7dab48fdc7))

## [1.19.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.18.0-alpha.1...v1.19.0-alpha.1) (2026-11-16)


### Features

* **profiles:** connected accounts with OAuth and published codes ([#196](https://github.com/myronsi/messenger-back/issues/196)) ([40a1c76](https://github.com/myronsi/messenger-back/commit/40a1c76b3a8a2bdba0f39a217a2b2be0abc173f0))

## [1.18.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.17.0-alpha.1...v1.18.0-alpha.1) (2026-11-16)


### Features

* **profiles:** pronouns, birthdays, profile music and backgrounds ([#193](https://github.com/myronsi/messenger-back/issues/193)) ([2b6bc46](https://github.com/myronsi/messenger-back/commit/2b6bc46be47a9f8ef106974a277fb3a41046bb83))

## [1.17.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.16.0-alpha.1...v1.17.0-alpha.1) (2026-11-12)


### Features

* **cache:** profile and sticker pack versions, ETags and live profile updates ([#189](https://github.com/myronsi/messenger-back/issues/189)) ([fb700e7](https://github.com/myronsi/messenger-back/commit/fb700e7308892cc137d459546f647ef5cb912da4))
* **chats:** archive, pinned chat order and Saved Messages ([#187](https://github.com/myronsi/messenger-back/issues/187)) ([9ba6216](https://github.com/myronsi/messenger-back/commit/9ba62162b51eac2be54fdaa23abc2b6875d41bc3))
* **chats:** delete a chat for me and clear history for me or everyone ([#188](https://github.com/myronsi/messenger-back/issues/188)) ([496a487](https://github.com/myronsi/messenger-back/commit/496a48785fd1801c92919d60abe04d3d72ddb702))
* **privacy:** separate last seen setting and sticker and upload typing actions ([#186](https://github.com/myronsi/messenger-back/issues/186)) ([8cfffb2](https://github.com/myronsi/messenger-back/commit/8cfffb29cb1e34c31affb9ca39a6b37c1a66f3b4))
* **profiles:** links and voice media, paged group members and groups in common ([#190](https://github.com/myronsi/messenger-back/issues/190)) ([4e12321](https://github.com/myronsi/messenger-back/commit/4e123219599436eb5149542ed4235f160b25b1fa))

## [1.16.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.15.0-alpha.1...v1.16.0-alpha.1) (2026-11-12)


### Features

* **messages:** keep rejected sends for the sender and list chat files ([#184](https://github.com/myronsi/messenger-back/issues/184)) ([8f87a2b](https://github.com/myronsi/messenger-back/commit/8f87a2bf8167faf278b51511649bea2a0d6c0396))

## [1.15.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.14.0-alpha.1...v1.15.0-alpha.1) (2026-11-10)


### Features

* **chats:** unread anchor in chat list, search query limit and default display name ([#180](https://github.com/myronsi/messenger-back/issues/180)) ([ed7e89d](https://github.com/myronsi/messenger-back/commit/ed7e89d8b27ef9d13238b803fdf2b1dce35aefec))
* **search:** prefix and German search with batched result loading ([#181](https://github.com/myronsi/messenger-back/issues/181)) ([34d4934](https://github.com/myronsi/messenger-back/commit/34d4934b1c4b9877f219d32b4707398f0c29055e))


### Performance Improvements

* **media:** faster photo upload and audio-only WebM as audio ([#182](https://github.com/myronsi/messenger-back/issues/182)) ([b5045fe](https://github.com/myronsi/messenger-back/commit/b5045fe4578e0e0439891a37edc5468d1bdb1f8a))

## [1.14.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.13.0-alpha.1...v1.14.0-alpha.1) (2026-11-10)


### Features

* **stickers:** sticker packs and sticker messages ([#177](https://github.com/myronsi/messenger-back/issues/177)) ([48c2b16](https://github.com/myronsi/messenger-back/commit/48c2b162f5eb08fec5b464e6764ef68a64802aa7))
* **stickers:** user sticker packs with share links and reports ([#179](https://github.com/myronsi/messenger-back/issues/179)) ([f581fbd](https://github.com/myronsi/messenger-back/commit/f581fbddff77eeba7f72d1f5b33bbfeee0271928))

## [1.13.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.12.0-alpha.1...v1.13.0-alpha.1) (2026-11-10)


### Features

* **realtime:** typing status for voice messages and a privacy switch ([#175](https://github.com/myronsi/messenger-back/issues/175)) ([bcb0904](https://github.com/myronsi/messenger-back/commit/bcb090472efb17a6386fc2334b537dd88fa9b22f))

## [1.12.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.11.0-alpha.1...v1.12.0-alpha.1) (2026-11-09)


### Features

* **media:** draw on images before and after sending ([#173](https://github.com/myronsi/messenger-back/issues/173)) ([1cd27ea](https://github.com/myronsi/messenger-back/commit/1cd27ea7af7d336159d67b2e67ac47b09c13bdd9))

## [1.11.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.10.0-alpha.1...v1.11.0-alpha.1) (2026-11-09)


### Features

* **media:** albums of photos and videos with video previews ([#171](https://github.com/myronsi/messenger-back/issues/171)) ([3c6ea2f](https://github.com/myronsi/messenger-back/commit/3c6ea2f7e3b1ddde681dfaf48aadab7fda711e9c))

## [1.10.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.9.0-alpha.1...v1.10.0-alpha.1) (2026-11-08)


### Features

* **auth:** approve device recovery without the old password ([#169](https://github.com/myronsi/messenger-back/issues/169)) ([783bf96](https://github.com/myronsi/messenger-back/commit/783bf96756112f0d2694085cd6f3c60e467aabc1))

## [1.9.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.8.0-alpha.1...v1.9.0-alpha.1) (2026-11-07)


### Features

* **calls:** end-to-end encrypted audio calls ([#167](https://github.com/myronsi/messenger-back/issues/167)) ([8bd1e97](https://github.com/myronsi/messenger-back/commit/8bd1e976295dd1fac787b9ee0b7e751fde427f8b))

## [1.8.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.7.0-alpha.1...v1.8.0-alpha.1) (2026-11-06)


### Features

* **auth:** device, passkey, email and QR sign-in recovery; locations; client version logs ([#159](https://github.com/myronsi/messenger-back/issues/159)) ([2d1264e](https://github.com/myronsi/messenger-back/commit/2d1264e721ec870f0d6a5f560083f5199b15a7fc))

## [1.7.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.6.0-alpha.1...v1.7.0-alpha.1) (2026-11-05)


### Features

* group member logs, link previews, moderator role and chat list fixes ([#157](https://github.com/myronsi/messenger-back/issues/157)) ([3a360e1](https://github.com/myronsi/messenger-back/commit/3a360e15363645108ddacfbf6a5e6b3c61b42520))

## [1.6.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.5.1-alpha.1...v1.6.0-alpha.1) (2026-11-04)


### Features

* **media:** serve a 1600 px display copy of large images ([#155](https://github.com/myronsi/messenger-back/issues/155)) ([a0cdc84](https://github.com/myronsi/messenger-back/commit/a0cdc846fef154fc8512f9f3943cddcb2101f878))

## [1.5.1-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.5.0-alpha.1...v1.5.1-alpha.1) (2026-11-04)


### Bug Fixes

* review findings for auth limits, privacy, realtime and reliability ([#153](https://github.com/myronsi/messenger-back/issues/153)) ([a23b3da](https://github.com/myronsi/messenger-back/commit/a23b3dadaa102c539ffb7b4576c56060b39c9332))

## [1.5.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.4.0-alpha.1...v1.5.0-alpha.1) (2026-11-03)


### Features

* **media:** let users delete their avatars ([e542c1a](https://github.com/myronsi/messenger-back/commit/e542c1ad6c7e592220887866215df9b45994c12a))
* **media:** versioned avatar URLs with a year-long cache ([#142](https://github.com/myronsi/messenger-back/issues/142)) ([ef1a3d5](https://github.com/myronsi/messenger-back/commit/ef1a3d566e09e65741098bf36eb71a0d33876de1))
* **messages:** forward and delete several messages at once ([e542c1a](https://github.com/myronsi/messenger-back/commit/e542c1ad6c7e592220887866215df9b45994c12a))
* **messages:** reply preview for replied-to messages outside the page ([#143](https://github.com/myronsi/messenger-back/issues/143)) ([0eaff15](https://github.com/myronsi/messenger-back/commit/0eaff15806ec7032dcfca92819cd3975a270b269))
* **privacy:** exceptions for every privacy choice, with database migration 000014 ([e542c1a](https://github.com/myronsi/messenger-back/commit/e542c1ad6c7e592220887866215df9b45994c12a))


### Bug Fixes

* **media:** vary cached downloads by Authorization ([#149](https://github.com/myronsi/messenger-back/issues/149)) ([2f15e64](https://github.com/myronsi/messenger-back/commit/2f15e642644b5be1bfc5317d08ae7954fd31544f))
* **messages,media:** charge every forwarded copy and serialise avatar deletes ([e542c1a](https://github.com/myronsi/messenger-back/commit/e542c1ad6c7e592220887866215df9b45994c12a))

## [1.4.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.3.0-alpha.1...v1.4.0-alpha.1) (2026-11-03)


### Features

* **messages:** allow removing the caption of a file message ([#141](https://github.com/myronsi/messenger-back/issues/141)) ([2495a55](https://github.com/myronsi/messenger-back/commit/2495a5522b64e71319c78aae010a6948653d9163))
* **notifications:** signed tokens for the sender avatar and Mark as read ([#139](https://github.com/myronsi/messenger-back/issues/139)) ([2359ff4](https://github.com/myronsi/messenger-back/commit/2359ff49583eca37863b578092f5bdd28b183c16))

## [1.3.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.2.0-alpha.1...v1.3.0-alpha.1) (2026-11-02)


### Features

* **messages:** allow editing the caption of file messages ([#137](https://github.com/myronsi/messenger-back/issues/137)) ([4b22b5a](https://github.com/myronsi/messenger-back/commit/4b22b5a73e748520704d6c77dad4c0f7f9467682))

## [1.2.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.1.0-alpha.1...v1.2.0-alpha.1) (2026-11-01)


### Features

* **notifications:** add durable message alerts and web push ([#136](https://github.com/myronsi/messenger-back/issues/136)) ([d543f41](https://github.com/myronsi/messenger-back/commit/d543f4179ef384a25e1e83d1874cd2a040f4f35d))


### Performance Improvements

* **ci:** parallelize backend setup and reuse release images ([#134](https://github.com/myronsi/messenger-back/issues/134)) ([4349dab](https://github.com/myronsi/messenger-back/commit/4349dab7fde1672a7eec8461c2a9d151b5d502cf))

## [1.1.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v1.0.0-alpha.1...v1.1.0-alpha.1) (2026-11-01)


### Features

* add single-use recovery keys with 2FA and session revocation ([#131](https://github.com/myronsi/messenger-back/issues/131)) ([472ba06](https://github.com/myronsi/messenger-back/commit/472ba06bdcd3cf7216e62f57cd2568f5716bc803))

## [1.0.0-alpha.1](https://github.com/myronsi/messenger-back/compare/v0.5.4...v1.0.0-alpha.1) (2026-10-11)


### Features

* **chats:** chat list, direct chats, pins, read markers and approval requests ([#118](https://github.com/myronsi/messenger-back/issues/118)) ([89dcef4](https://github.com/myronsi/messenger-back/commit/89dcef4b17dfbd03408372975eb1851e669ade39))
* **deploy:** release and deploy the Go backend ([#127](https://github.com/myronsi/messenger-back/issues/127)) ([97460c8](https://github.com/myronsi/messenger-back/commit/97460c864b3fdd6f483cd0f80289f7cf1fba18a0))
* **events:** domain events on Redis streams and a worker that consumes them ([#115](https://github.com/myronsi/messenger-back/issues/115)) ([66decd8](https://github.com/myronsi/messenger-back/commit/66decd88545a1f47728cf4f93f8ac02ff853168f))
* **groups:** groups, members, roles, ownership, avatars and invitations ([#120](https://github.com/myronsi/messenger-back/issues/120)) ([ca8591b](https://github.com/myronsi/messenger-back/commit/ca8591bf4455da576191d5cf6c89ba41a3003b77))
* **media:** uploads checked by content, authenticated downloads and avatars ([#116](https://github.com/myronsi/messenger-back/issues/116)) ([10ab92c](https://github.com/myronsi/messenger-back/commit/10ab92c768eb1d961fe0983f7620745b861ab14f))
* **messages:** history, sending, editing, deleting, forwarding and media lists over HTTP ([#119](https://github.com/myronsi/messenger-back/issues/119)) ([91240d0](https://github.com/myronsi/messenger-back/commit/91240d00bcd9b46736fd2e977595d5f1d6470b3a))
* **messages:** ScyllaDB message store with Snowflake IDs ([#113](https://github.com/myronsi/messenger-back/issues/113)) ([611491b](https://github.com/myronsi/messenger-back/commit/611491b4c1d90e91c30b703a556f741ed0af6787))
* **migrate:** copy the Python backend's data into the Go backend ([#123](https://github.com/myronsi/messenger-back/issues/123)) ([18a183a](https://github.com/myronsi/messenger-back/commit/18a183af3dd7f994bfee1543811f2b1ebea7f62f))
* **realtime:** WebSocket gateway with delivery across instances ([#114](https://github.com/myronsi/messenger-back/issues/114)) ([842b1c6](https://github.com/myronsi/messenger-back/commit/842b1c6540cad9542d4d8e73fb37ac0620ffe43a))
* **redis:** presence, pub/sub, unread counters, membership cache and rate limits ([#111](https://github.com/myronsi/messenger-back/issues/111)) ([cbaf893](https://github.com/myronsi/messenger-back/commit/cbaf8935bee778e0f95e9f5525b310ae3da5519f))
* **search:** Elasticsearch message search fed by the event streams ([#121](https://github.com/myronsi/messenger-back/issues/121)) ([7275a18](https://github.com/myronsi/messenger-back/commit/7275a182f05a3e4ef14a4404dc0b506592a31173))
* **users:** profile, privacy, blocking, contact names, user search and /meta ([#117](https://github.com/myronsi/messenger-back/issues/117)) ([1459903](https://github.com/myronsi/messenger-back/commit/145990384eeb18aeda6829ee26761e8f0f1cfba6))


### Bug Fixes

* **api:** not ready until message ids can be issued ([#128](https://github.com/myronsi/messenger-back/issues/128)) ([6dbb8db](https://github.com/myronsi/messenger-back/commit/6dbb8db2250d50e12b681ce59395fc7f41e401ce))
* **migrate:** messages of skipped chats no longer stop the run ([#126](https://github.com/myronsi/messenger-back/issues/126)) ([6e5ef2e](https://github.com/myronsi/messenger-back/commit/6e5ef2e44c37943c1b07eab7a297e56552a7e9d0))


### Miscellaneous Chores

* release 1.0.0-alpha.1 ([#129](https://github.com/myronsi/messenger-back/issues/129)) ([3db86e4](https://github.com/myronsi/messenger-back/commit/3db86e4449bca0a13703027fa3d66d7e870143aa))

## [0.5.4](https://github.com/myronsi/messenger-back/compare/v0.5.3...v0.5.4) (2026-10-10)


### Bug Fixes

* **deploy:** free disk space and pull before switching the image ([#109](https://github.com/myronsi/messenger-back/issues/109)) ([eb69b59](https://github.com/myronsi/messenger-back/commit/eb69b593c486125ed49912b066fe88fccfe38959))

## [0.5.3](https://github.com/myronsi/messenger-back/compare/v0.5.2...v0.5.3) (2026-10-10)


### Features

* authentication, sessions and 2FA ([#106](https://github.com/myronsi/messenger-back/issues/106)) ([8b65329](https://github.com/myronsi/messenger-back/commit/8b65329ffae2960aaa0906028426910495b76a52))
* development stack with PostgreSQL, Redis, ScyllaDB, Elasticsearch and S3 ([#104](https://github.com/myronsi/messenger-back/issues/104)) ([7986499](https://github.com/myronsi/messenger-back/commit/7986499d0d6ef7074af649f538df0cb06a6f44e1))
* Go project skeleton, tooling, CI and observability ([#102](https://github.com/myronsi/messenger-back/issues/102)) ([3dcb044](https://github.com/myronsi/messenger-back/commit/3dcb044dc80b0983e4339e6d034559e0e8b3e0f7))
* PostgreSQL schema v2, migrations and typed data access ([#105](https://github.com/myronsi/messenger-back/issues/105)) ([6713383](https://github.com/myronsi/messenger-back/commit/671338356df9ade9b1e3e746de73fc4daf8a1107))


### Bug Fixes

* **deps:** build with Go 1.27.2 and x/net v0.60.0 ([#108](https://github.com/myronsi/messenger-back/issues/108)) ([8d79bb6](https://github.com/myronsi/messenger-back/commit/8d79bb6b83ab386acb8112316ac46c9b274f5a48))
* keep image decoding and Argon2 off the event loop ([#107](https://github.com/myronsi/messenger-back/issues/107)) ([7a432b4](https://github.com/myronsi/messenger-back/commit/7a432b409c7ad77e720eb13b1778c6f0a136639c))

## [0.5.2](https://github.com/myronsi/messenger-back/compare/v0.5.1...v0.5.2) (2026-10-04)


### Features

* **api:** define API contract v2 and publish it as @myronsi/messenger-api ([#99](https://github.com/myronsi/messenger-back/issues/99)) ([b6120a7](https://github.com/myronsi/messenger-back/commit/b6120a73a5c5dcd42cc5c5a2bc85b769d670693a))
* **api:** expose versions, reject outdated clients and publish release images ([#96](https://github.com/myronsi/messenger-back/issues/96)) ([ce009b1](https://github.com/myronsi/messenger-back/commit/ce009b12e078f3e117d64f6a90043e0e80a1e287))

## [0.5.1](https://github.com/myronsi/messenger-back/compare/v0.5.0...v0.5.1) (2026-10-03)


### Features

* add GET /version endpoint ([#94](https://github.com/myronsi/messenger-back/issues/94)) ([3496ef2](https://github.com/myronsi/messenger-back/commit/3496ef27675a31c20aed821e80958ca1a0329b49))

## [0.5.0](https://github.com/myronsi/messenger-back/compare/v0.4.6...v0.5.0) (2026-10-03)


### Miscellaneous Chores

* release 0.5.0 ([#92](https://github.com/myronsi/messenger-back/issues/92)) ([ea4915e](https://github.com/myronsi/messenger-back/commit/ea4915e644ef12dfb0dfa0647a1d10621567cdc6))

## [0.4.6](https://github.com/myronsi/messenger-back/compare/v0.4.5...v0.4.6) (2026-10-03)


### Features

* **media:** store image dimensions and thumbnails for chat images ([12485f1](https://github.com/myronsi/messenger-back/commit/12485f199cd7db578dca81e5ee9881fb9092d123))
* **media:** store image dimensions and thumbnails for chat images ([ce55558](https://github.com/myronsi/messenger-back/commit/ce55558526e33904ba48df60e101c053e8916767))


### Bug Fixes

* track image_metadata module and its tests ([35e3c64](https://github.com/myronsi/messenger-back/commit/35e3c6429db145de644fc7e1f0881e04278f6399))

## [0.4.5](https://github.com/myronsi/messenger-back/compare/v0.4.4...v0.4.5) (2026-10-03)


### Bug Fixes

* **security:** authorize WebSocket events and authenticate with one-time tickets ([85b95b7](https://github.com/myronsi/messenger-back/commit/85b95b7e4225175dc48a09b9526a661807b07e9f))
* **security:** authorize WebSocket events and authenticate with one-time tickets ([886ce70](https://github.com/myronsi/messenger-back/commit/886ce703d4f44846995d11fc7c8291af4446c4c6))
* **security:** close sockets when a session ends and accept only own uploads over WS ([ede9e85](https://github.com/myronsi/messenger-back/commit/ede9e85c27dba59910892f1665d77a5a52544ea6))

## [0.4.4](https://github.com/myronsi/messenger-back/compare/v0.4.3...v0.4.4) (2026-10-02)


### Bug Fixes

* **auth:** harden password recovery and throttle auth endpoints ([00aec04](https://github.com/myronsi/messenger-back/commit/00aec042ead224458c4495ce8c5002b58637d5e1))
* **auth:** recover password with one user-held part ([3d86be0](https://github.com/myronsi/messenger-back/commit/3d86be06c430ebfe4d91dd35d621b9a42b076908))
* **auth:** validate usernames and stop using them as file paths ([d74e124](https://github.com/myronsi/messenger-back/commit/d74e124bddb6e2d07f785047b572017f1eb0ef57))
* **auth:** validate usernames and stop using them as file paths ([e75be0d](https://github.com/myronsi/messenger-back/commit/e75be0daa644132ffd5853ea993b3fcc100ef000))
* **security:** configure CORS and trusted hosts from the environment ([727ee05](https://github.com/myronsi/messenger-back/commit/727ee054bd61b4010c5bba57041647886da5a682))
* **security:** configure CORS and trusted hosts from the environment ([5ffc282](https://github.com/myronsi/messenger-back/commit/5ffc2829396845989169ab8370824a5f0c38b86e))
* **security:** validate uploads by content and re-encode avatars ([67341e5](https://github.com/myronsi/messenger-back/commit/67341e55321ccd8f276aed0bc195f7d1353c4be8))
* **security:** validate uploads by content and re-encode avatars ([f71a326](https://github.com/myronsi/messenger-back/commit/f71a32654df62389eb0b9e1a02b57c41086140f2))
* **users:** make username search case-insensitive ([1c39d3e](https://github.com/myronsi/messenger-back/commit/1c39d3eb00142d266773c87aacaeaf91d1c75129))
* **users:** make username search case-insensitive ([d10a0d1](https://github.com/myronsi/messenger-back/commit/d10a0d1cffe2431be7542aa330a9b139b830b732))
* **ws:** stop leaking chat-list events to non-members ([6844d6a](https://github.com/myronsi/messenger-back/commit/6844d6a26f2f195f2dcf70ea77d528a7087971f0))
* **ws:** stop leaking chat-list events to non-members ([f7ab522](https://github.com/myronsi/messenger-back/commit/f7ab522f7ae2564385b83862bc1600f7de9a58e6))

## [0.4.3](https://github.com/myronsi/messenger-back/compare/v0.4.2...v0.4.3) (2026-10-02)


### Bug Fixes

* ship valid built-in avatars (default, group, deleted) ([9ad112e](https://github.com/myronsi/messenger-back/commit/9ad112e9c15c2de85026dcbf6360a88c44838457))
* ship valid built-in avatars (default, group, deleted) ([f0e4849](https://github.com/myronsi/messenger-back/commit/f0e48491ff637eb32d7876c2c214e7335e970c88))
* use proper silhouette artwork for built-in avatars ([f609c09](https://github.com/myronsi/messenger-back/commit/f609c094c9a22de7aa6eff483f4b1b18f3a60352))
* use proper silhouette artwork for built-in avatars ([5a36844](https://github.com/myronsi/messenger-back/commit/5a36844f3756c7d4e65b2e44c61b722e1723a909))

## [0.4.2](https://github.com/myronsi/messenger-back/compare/v0.4.1...v0.4.2) (2026-10-02)


### Bug Fixes

* scope session cookies to the proxy path so media and refresh work behind /api ([554dcfe](https://github.com/myronsi/messenger-back/commit/554dcfe454f716a159299fbfe084676ac8ac363a))
* scope session cookies to the proxy path so media and refresh work behind /api ([e07c146](https://github.com/myronsi/messenger-back/commit/e07c1465a56ef4cf2532eddc7a8f916fd467708f))

## [0.4.1](https://github.com/myronsi/messenger-back/compare/v0.4.0...v0.4.1) (2026-10-02)


### Bug Fixes

* **MSGC-36:** drop the legacy placeholder key and TOTP migration ([28f30fb](https://github.com/myronsi/messenger-back/commit/28f30fb6d0a8d77994d4c74804330db6875bccc1))
* **MSGC-36:** load JWT secret from env and harden recovery and 2FA tokens ([3926e6d](https://github.com/myronsi/messenger-back/commit/3926e6d0ba8d1d621b92f3196486950316b6ab85))
* **MSGC-36:** load JWT secret from env and harden recovery and 2FA tokens ([3866f36](https://github.com/myronsi/messenger-back/commit/3866f36aa46780a9e255ec8ed978be7c7fa89ae8))
* **MSGC-37:** deliver chat-list and presence events only to chat members ([42c02ac](https://github.com/myronsi/messenger-back/commit/42c02ac9fa41daad5eb5a9892e5e2d6cb30adaa3))
* **MSGC-37:** deliver chat-list and presence events only to chat members ([46fb809](https://github.com/myronsi/messenger-back/commit/46fb809bd580cfe95978361d677e51140f2a5592))
* **MSGC-38:** stop logging recovery secrets and message contents ([ab2473f](https://github.com/myronsi/messenger-back/commit/ab2473fdbb683213fcd26acc800bd2df76dc57f0))
* **MSGC-38:** stop logging recovery secrets and message contents ([b23ec3b](https://github.com/myronsi/messenger-back/commit/b23ec3ba81dc1c693ab6e7dc21b9d0c8efc901d3))
* **MSGC-40:** add authenticated media route ([e1ef8d5](https://github.com/myronsi/messenger-back/commit/e1ef8d51166fb670284dcb1fe4f25a881ae1cbb9))
* **MSGC-40:** serve uploads and avatars only to authorised users ([dba30e0](https://github.com/myronsi/messenger-back/commit/dba30e06128b7d494300d0e19aa7d44d47a963e8))
* **MSGC-40:** serve uploads and avatars only to authorised users ([a3f5531](https://github.com/myronsi/messenger-back/commit/a3f5531704a8fec7462bf74e25e0a61bd306849d))

## 0.4.0 – baseline

Baseline before versioning: the state of `master` when Semantic Versioning was adopted. Later entries are generated by release-please (MSGC-58).

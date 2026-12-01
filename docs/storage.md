# Storage

What is stored, where, in which format, who writes it and who reads it. The components that use these stores are in the
[architecture](architecture.md); the API that exposes some of this data is in [api.md](api.md).

| Store | Purpose | Lifetime |
| --- | --- | --- |
| **Firestore** | the live state: pixels, per-user counters, global settings, authors' names | kept until deleted by hand (a clear does not delete anything) |
| **Bucket `<project>-snapshots`** | images of the grid, rebuilt from Firestore | tiles kept; old versions 7 days; `get/` files 1 day |
| **Secret Manager** | the Discord public key | kept |
| **Bucket `<project>-functions-src`** | the zipped source of the functions, used to build them | replaced at each deployment |
| **Pub/Sub** | queued messages and failed messages | 7 days |
| **Artifact Registry** | the front's container image | managed by the front's pipeline |
| **Terraform state** (bucket `<project>-tfstate-eu`) | what Terraform has deployed | kept, one state per stack and environment |

## 1. Firestore

One database per project: `(default)`, **native mode**, in the region `europe-west1`. Four collections.

### 1.1 `pixels/{x}_{y}`: the canvas

One document per pixel **that has been drawn**. The identifier is the coordinates (for example `4975_5065`), so a pixel
is found and overwritten without a search. An empty cell has no document.

| Field | Type | Meaning |
| --- | --- | --- |
| `x`, `y` | integer | coordinates, 0 to 9999 |
| `color` | integer | palette number (1 to 16), **not** an RGB value |
| `user_id` | string | the Discord identifier of the author |
| `chunk` | string | the 500 × 500 block, `cx_cy` (for example `9_10`), computed from `x` and `y` |
| `updated_at` | timestamp | **the time the message was published**, not the time of the write |

Notes:

- `updated_at` is the publication time of the queue message (or its original time, for a replayed message). It is what
  orders concurrent writes: a message only overwrites a pixel whose `updated_at` is older. The result does not depend on
  the order in which Pub/Sub delivers.
- Writing a pixel is a **transaction** (read, then write), so two messages for the same cell cannot overwrite each other
  the wrong way round.
- Documents are never deleted. `/admin clear` writes a date in `config/state` instead (see below); readers ignore any
  pixel older than that date.
- The size is bounded by the grid: at most 100 million documents, in practice the number of pixels actually drawn
  (about 7 800 on `prd` at the time of writing).

**Written by:** `draw-pixel`. **Read by:** the front (real time), `get-pixel`, `create-snapshot`.

### 1.2 `ratelimits/{user_id}`: the per-minute counter

One document per user who drew. It is readable by the front, which uses it to show a countdown.

| Field | Type | Meaning |
| --- | --- | --- |
| `window` | integer | the current minute (unix seconds divided by 60, server clock) |
| `count` | integer | pixels accepted in that minute |
| `max` | integer | the limit applied at the last write (the front reads it to know when drawing resumes) |
| `limit` | integer | a limit set for this user by `/admin ratelimit`; absent = the default limit; `0` = blocked |
| `limit_at` | timestamp | when that limit was set (a command only applies if it is newer) |

The counter is a **fixed one-minute window**: when `window` is not the current minute, `count` starts again from zero. A
client that reads a document of another minute must count `0`.

**When no counter is written.** From **20 000 pixels per minute and above** the limit is "unlimited" and the counter is
not written at all. This avoids a hot document: one user sending thousands of pixels per second made every transaction
fight over the same counter (measured: 93 % of the transactions aborted, 40 pixels per second). Without it, the same test
ran at 1 192 pixels per second.

**Written by:** `draw-pixel` (`window`, `count`, `max`) and `admin-cmd` (`limit`, `limit_at`). **Read by:** `draw-pixel`
and the front.

### 1.3 `config/state`: the global settings

A single document, written only by administrators.

| Field | Type | Meaning |
| --- | --- | --- |
| `paused`, `paused_at` | boolean, timestamp | drawing paused by `/admin pause` (and when) |
| `cleared_at` | timestamp | the last `/admin clear`: every pixel with an older `updated_at` counts as empty |
| `default_limit`, `default_limit_at` | integer, timestamp | the global limit set by `/admin ratelimit` (absent = the environment's default) |

Every `*_at` field is the publication time of the command. A command only changes a value when its time is newer than the
stored one, so a retried or replayed command can never undo a more recent decision.

**Written by:** `admin-cmd`. **Read by:** `draw-pixel` (clear date, default limit), `proxy` and `discord-proxy` (pause),
`get-pixel` and `create-snapshot` (clear date), and the front. The readers keep the value in memory for a few seconds
(10 for the limit), which is why a change takes up to 10 seconds to apply.

### 1.4 `users/{user_id}`: the authors shown in the inspector

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string | the Discord username (the @) |
| `avatar` | string | the Discord avatar hash; absent for the default avatar |
| `updated_at` | timestamp | publication time of the pixel that brought this name |

**Written by:** `draw-pixel`, from the name and avatar the proxies send with each pixel, only when they changed since
that instance last wrote them, and at most once an hour otherwise (not once per pixel). The write only applies when its
`updated_at` is newer than the stored one, so a late or replayed message never brings back an old name. Values that
don't look like Discord's are dropped. **Read by:** the
front, once per author when a pixel is inspected, and `get-pixel`.

Why not in the pixel: the front downloads pixels by thousands to draw the canvas, and Firestore's web SDK always sends
whole documents. Kept apart, the name and avatar cost nothing per pixel and are read only on a click. Like the rest of
the database they are public: Discord shows the same name and avatar to anyone.

### 1.5 Index

One composite index on `pixels`: `chunk` ascending, then `updated_at` ascending. The front asks for "the pixels of these
chunks that changed after this date", and Firestore refuses a query that mixes an equality and a range without this
index. It is created by Terraform.

### 1.6 Security rules

Defined in [`firestore.tf`](../infra/serverless/firestore.tf) and enforced for the **browser** (the functions use
service accounts and are not subject to the rules).

| Path | Rule |
| --- | --- |
| `pixels/*` | read for anyone, **write never** |
| `config/state` | a single document can be read (`get`), no listing |
| `ratelimits/{user}` | a single document can be read (`get`), no listing |
| `users/{user}` | a single document can be read (`get`), no listing |
| everything else | closed |

A pixel holds nothing secret (the Discord identifier of an author is already visible on the canvas), a counter only
holds numbers, and a user document only the public Discord name and avatar. No client can write: every change goes through the gateway and the functions.

## 2. The snapshot bucket

`<project>-snapshots` (for instance `servtkt-cloudnative-prd-snapshots`), in `europe-west1`. It holds **images** built from
Firestore. If it were lost, `create-snapshot` could rebuild it entirely from the database (a "full" rebuild, asked with the
message `{"full": true}`).

| Path | Content | Written by | Read by |
| --- | --- | --- | --- |
| `tiles/{cx}_{cy}.png` | one image per 500 × 500 chunk (at most 20 × 20 = 400) | `create-snapshot` | `create-snapshot`, `render-grid` |
| `meta/last_snapshot.json` | where the last pass stopped | `create-snapshot` | `create-snapshot`, `render-grid` |
| `snapshots/<UTC timestamp>.png` | the whole grid, kept by each `/snapshot` | `render-grid` | the user, through a signed link |
| `get/<UTC timestamp>.png` | the grid when a `/get` image is too big to attach | `render-grid` | the user, through a signed link |

- **Tiles** are paletted PNG files (one byte per pixel) with maximum compression, so an almost empty chunk weighs very
  little. A chunk without any pixel has no file.
- **`meta/last_snapshot.json`** has three fields: `updated_until` (every pixel changed up to that instant is in the
  images), `generated_at`, and `cleared_at` (the last clear already applied to the images). The next pass starts from
  `updated_until`, with a small overlap so that a pixel replayed late is not missed.
- After a **clear**, the tiles are rebuilt from the clear date and the chunks left without any pixel are deleted.
- The images are **at most 5 minutes behind** Firestore.

**Properties**

| Setting | Value | Why |
| --- | --- | --- |
| Public access | prevented, on top of uniform bucket-level access | the bucket is never public, even by a mistake in the permissions |
| Versioning | on; a replaced version is deleted after **7 days** | a short history of the tiles, without growing forever |
| `get/` lifecycle | files deleted after **1 day** | a signed link lasts one hour, so a day is enough |
| `force_destroy` | on | an environment must be destroyable even when it holds images |

**Access.** Among the application's service accounts, only two can use the bucket, each with the object administrator
role on this bucket: `create-snapshot` and `render-grid`. Nobody downloads from it directly. Discord receives either the image itself or a
**signed link** valid one hour. The link is signed through the IAM `signBlob` API with the identity of the function, so no
private key exists anywhere.

## 3. Other stores

- **Secret Manager.** One secret, `discord-public-key`, with automatic replication. It holds the Discord application's
  **public** key, used to check signatures. Among the application's service accounts, only `discord-proxy` may read it (secret accessor on that secret alone).
  The key is public by nature, so Terraform writes it from the variable `discord_public_key` of the environment (when the
  variable is empty, no version is created and the value is entered by hand). The bot token is **not**
  stored anywhere (see [security](security.md)).
- **Bucket `<project>-functions-src`.** Terraform zips each function's source and uploads it here; Cloud Run builds the
  function from it. Nothing else is stored there.
- **Pub/Sub.** Topics and dead-letter queues keep a message for **7 days**. The pixel subscription also keeps
  acknowledged messages for 7 days. The `*-dlq-hold` subscriptions keep failed messages readable so that they can be
  replayed (see [operations](operations.md)).
- **Terraform state.** One state file per stack and environment, in a bucket created before the stacks
  (`<project>-tfstate-eu`) and configured in each stack's `backends/<env>.hcl`.

## 4. Where a piece of data goes

| Event | Firestore | Bucket |
| --- | --- | --- |
| A pixel is drawn | `pixels/{x}_{y}` written; `ratelimits/{user}` updated (below 20 000 per minute) | nothing yet |
| 5 minutes pass | read (changed pixels) | the affected `tiles/` rewritten, `meta/` updated |
| `/get` | nothing | `tiles/` read; `get/` written only if the image is big |
| `/snapshot` | nothing | `tiles/` read; `snapshots/<time>.png` written |
| `/admin clear` | `config/state.cleared_at` set (no document deleted) | a snapshot is triggered at once: the tiles are rebuilt and the empty ones deleted |
| `/admin ratelimit` | `config/state` or `ratelimits/{user}` updated | nothing |
| `/admin pause` | `config/state.paused` set | nothing |

## 5. Source files

| Topic | Files |
| --- | --- |
| Firestore database, index, security rules | [`infra/serverless/firestore.tf`](../infra/serverless/firestore.tf) |
| Writing pixels (transactions, ordering) | [`draw_pixel/store.go`](../app/functions/draw_pixel/store.go), [`draw_pixel/function.go`](../app/functions/draw_pixel/function.go) |
| The counter and the limits | [`draw_pixel/ratelimit.go`](../app/functions/draw_pixel/ratelimit.go), [`draw_pixel/limits.go`](../app/functions/draw_pixel/limits.go) |
| `config/state` (read) | [`draw_pixel/config.go`](../app/functions/draw_pixel/config.go), [`proxy/pause.go`](../app/functions/proxy/pause.go), [`get_pixel/cleared.go`](../app/functions/get_pixel/cleared.go) |
| `config/state` and `ratelimits` (written by `/admin`) | [`admin_cmd/store.go`](../app/functions/admin_cmd/store.go), [`admin_cmd/function.go`](../app/functions/admin_cmd/function.go) |
| Reading one pixel | [`get_pixel/store.go`](../app/functions/get_pixel/store.go) |
| Making the tiles | [`create_snapshot/snapshot.go`](../app/functions/create_snapshot/snapshot.go) (algorithm, tile format, `meta`), [`create_snapshot/store.go`](../app/functions/create_snapshot/store.go) (Firestore source, bucket) |
| Reading tiles, writing `snapshots/` and `get/`, signed links | [`render_grid/store.go`](../app/functions/render_grid/store.go), [`render_grid/grid.go`](../app/functions/render_grid/grid.go), [`render_grid/function.go`](../app/functions/render_grid/function.go) |
| The snapshot bucket, its lifecycle and permissions | [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf) |
| The functions' source bucket | [`infra/serverless/main.tf`](../infra/serverless/main.tf) (`google_storage_bucket.functions_src`) |
| The secret and who may read it | [`infra/serverless/secrets.tf`](../infra/serverless/secrets.tf), [`infra/serverless/main.tf`](../infra/serverless/main.tf) |
| Queues' retention and dead-letter queues | [`infra/serverless/messaging.tf`](../infra/serverless/messaging.tf), [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf) |
| How the front reads the data | [`app/frontend/src/data/FirestorePixelSource.ts`](../app/frontend/src/data/FirestorePixelSource.ts), [`ChunkSync.ts`](../app/frontend/src/data/ChunkSync.ts), [`rateLimitDoc.ts`](../app/frontend/src/data/rateLimitDoc.ts), [`serverState.ts`](../app/frontend/src/data/serverState.ts) |
| Tests that show the expected behaviour | [`draw_pixel/ratelimit_test.go`](../app/functions/draw_pixel/ratelimit_test.go), [`draw_pixel/config_test.go`](../app/functions/draw_pixel/config_test.go), [`create_snapshot/snapshot_test.go`](../app/functions/create_snapshot/snapshot_test.go), [`render_grid/render_test.go`](../app/functions/render_grid/render_test.go) |

## 6. Related documents

- [Architecture](architecture.md): the components that use these stores.
- [API and Discord commands](api.md): what clients can read and the commands that change the settings.

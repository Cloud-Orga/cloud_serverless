# Architecture

A collaborative pixel canvas (a 10 000 × 10 000 grid), built **serverless and event-driven** on Google Cloud.
People draw from a web front (Discord OAuth2) or with Discord slash commands; every drawing goes through an
API Gateway, a queue, and a worker before it reaches the database. The front shows the result in real time.

| | |
| --- | --- |
| Cloud | Google Cloud, region `europe-west1` |
| Environments | `dev` (`servtkt-cloudnative-dev`) and `prd` (`servtkt-cloudnative-prd`), two isolated projects with the same resources |
| Infrastructure | Terraform (six stacks), deployed by GitHub Actions through OIDC / Workload Identity (no cloud key in GitHub) |
| Code | Go 1.27 Cloud Run functions (gen2) for the back end, a static React front served by Cloud Run |

## 1. The diagram

![Architecture diagram](flow.png)

How to read it:

- An arrow goes **from the caller to the callee** (a function calling Firestore, a topic delivering to a function).
- **Red**: everything that talks to Discord. **Blue**: the web client path and the snapshot chain. **Green**: calls inside
  the project. **Orange**: reading one pixel. **Black**: observability (logs, traces, metrics). **Dotted**: a deferred
  answer, or a read of the shared state.
- The box named *Client Serverless* in the picture is the **front**: a Cloud Run service (nginx container).
- Every inbound call passes through the API Gateway, except the browser **reading** Firestore directly for the
  real-time display (read-only, see [section 5](#5-design-principles)). Calls **from** our functions **to** Discord leave
  directly (the dotted red line).

## 2. Components

### 2.1 Entry points

| Component | Type | Role |
| --- | --- | --- |
| `front` | Cloud Run service (nginx, port 8080) | Serves the web app. Public. Image stored in Artifact Registry. |
| `pixel-gw` | API Gateway | The single entry point of the API (see below). |
| `proxy` | Cloud Run function (entry point `Proxy`) | Web path of `POST /draw`. Checks the Discord token, then publishes the pixel. |
| `discord-proxy` | Cloud Run function (entry point `DiscordProxy`) | Discord path. Checks the signature, then answers or queues the command. |
| `get-pixel` | Cloud Run function (entry point `GetPixel`) | `GET /pixel`: reads one pixel. |

**Gateway routes**

| Route | Goes to | Authentication |
| --- | --- | --- |
| `POST /draw` | `proxy` | API key, plus the user's Discord token (`Authorization: Bearer …`) |
| `GET /pixel` | `get-pixel` | API key |
| `POST /discord` | `discord-proxy` | **No API key**: Discord cannot send one. The request is authenticated by Discord's Ed25519 signature, checked in the function. |
| `GET /discord` | `discord-proxy` | None. A fixed `200` reply used only by the [warm-up probe](#26-scheduled-jobs). |
| `OPTIONS` on `/draw`, `/pixel` | the same function | CORS pre-flight |

**What each entry function does**

- **`proxy`** verifies the user's Discord token with `GET /users/@me` (the answer is cached in memory: 5 minutes when
  valid, 30 seconds when refused; failures are never cached), checks that drawing is not paused (read from
  `config/state`, cached), validates the pixel, and publishes it on `pixel-events`.
- **`discord-proxy`** checks the Ed25519 signature with the public key kept in Secret Manager. For `/draw` it publishes
  on `pixel-events` and answers at once. For `/admin`, `/get` and `/snapshot` it publishes on `discord-command` (with the
  command name as a message attribute) and answers "thinking…" (a deferred reply).
- **`get-pixel`** reads `pixels/{x}_{y}` (and the clear date in `config/state`) and returns the pixel.

All three share the same runtime settings: 1 vCPU, 512 MB, 40 concurrent requests per instance. `proxy` and
`discord-proxy` keep **one instance always warm** (`min_instances = 1`).

### 2.2 Workers

Workers are Cloud Run functions **triggered by Pub/Sub** (push subscriptions authenticated with an OIDC token).

| Worker | Triggered by | Does |
| --- | --- | --- |
| `draw-pixel` | `pixel-events` | Validates the message, ignores it if it was published before the last `/admin clear`, applies the per-user rate limit, and writes the pixel in Firestore (one transaction with the user's counter, or the pixel alone when the limit is "unlimited"). 1 vCPU, 512 MB, 40 requests per instance, one instance always warm. |
| `admin-cmd` | `discord-command`, filter `command = "admin"` | Checks that the caller has an admin Discord role, then runs `pause`, `resume`, `clear` or `ratelimit` (writes `config/state` and `ratelimits`). After `clear` it triggers a snapshot. Answers through the Discord webhook. |
| `render-grid` | `discord-command`, filter `command = "get"` or `"snapshot"` | Assembles the whole grid from the tiles in the bucket and answers through the Discord webhook. `/get`: the image attached when it is 8 MiB or less, otherwise saved under `get/` and sent as a signed link. `/snapshot`: always saved as a dated image under `snapshots/` and sent as a signed link (valid one hour). 1 GB, 300 s timeout. |
| `create-snapshot` | `snapshot` | Reads the pixels changed since the last pass and redraws the affected tiles in the bucket. At most **one instance** at a time. 512 MB, 300 s timeout. |

`render-grid` never reads Firestore: it only reads the tiles that `create-snapshot` prepared.

### 2.3 Queues (Pub/Sub)

| Topic | Published by | Subscription | Consumer | Failures |
| --- | --- | --- | --- | --- |
| `pixel-events` | `proxy`, `discord-proxy` | `pixel-events-worker` | `draw-pixel` | 10 attempts (back-off 5 s to 120 s), then `pixel-events-dlq` |
| `discord-command` | `discord-proxy` | `discord-command-admin` (filter `command = "admin"`) | `admin-cmd` | 5 attempts, then `discord-command-dlq` |
| | | `discord-command-grid` (filter `command = "get"` or `"snapshot"`) | `render-grid` | |
| `snapshot` | Cloud Scheduler, `admin-cmd` | `snapshot-worker` | `create-snapshot` | 5 attempts, then `snapshot-dlq` |

- Each dead-letter topic has a `*-dlq-hold` subscription so the failed messages stay readable. Topics keep messages
  for **7 days**.
- **`/snapshot` (the Discord command) and the `snapshot` topic are different things.** The command goes through
  `discord-command` to `render-grid`, which *reads* the latest tiles. The `snapshot` topic feeds `create-snapshot`,
  which *makes* the tiles.
- A message that is replayed from a dead-letter queue carries its original publication time (attribute
  `original_publish_time`), so a replayed pixel never overwrites a newer one.

### 2.4 Data stores

The details of each store are in the storage document. In short:

| Store | Holds | Written by | Read by |
| --- | --- | --- | --- |
| **Firestore** (`(default)`, native mode) | `pixels/{x}_{y}`, `ratelimits/{user}`, `config/state`, `users/{user}` | `draw-pixel`, `admin-cmd` | the front (real time), `get-pixel`, `create-snapshot`, `draw-pixel`, both proxies, `admin-cmd` |
| **Bucket `<project>-snapshots`** (private, versioned) | `tiles/`, `meta/last_snapshot.json`, `snapshots/`, `get/` | `create-snapshot` (`tiles/`, `meta/`), `render-grid` (`snapshots/`, `get/`) | `create-snapshot` (`tiles/`, `meta/`), `render-grid` (`tiles/`, `meta/`) |
| **Secret Manager** | `discord-public-key` | Terraform | `discord-proxy` |
| **Bucket `functions_src`** | the zipped source of each function | Terraform | Cloud Run functions build |

### 2.5 Discord

Discord appears twice in the picture, in two roles:

1. It **calls us** (`POST /discord`, signed) when somebody uses a slash command.
2. We **call it**: the proxy checks a user's token (`GET /users/@me`), and the workers `admin-cmd` and `render-grid`
   edit the original "thinking…" message through its webhook (`PATCH /webhooks/{app}/{token}/messages/@original`).
   The token comes with the command and is valid 15 minutes.

### 2.6 Scheduled jobs

| Job (Cloud Scheduler) | Frequency | Action |
| --- | --- | --- |
| `snapshot-every-5-minutes` | every 5 minutes | publishes an empty message on `snapshot` |
| `gateway-warmer` | every 5 minutes | `GET /discord` through the gateway |

The warm-up probe exists because API Gateway has no minimum instance. Measured on `dev`: after about 40 minutes without
traffic, the first call took **3.0 s** (Discord gives 3 s), against 0.1 s once warm. With the probe, the gateway stays
awake and the first `/draw` after a pause answered in 0.13 s.

## 3. The main flows

### 3.1 Drawing from the web

```mermaid
sequenceDiagram
    participant B as Browser (front)
    participant G as API Gateway
    participant P as proxy
    participant D as Discord API
    participant Q as pixel-events
    participant W as draw-pixel
    participant F as Firestore

    B->>G: POST /draw (API key + Discord token)
    G->>P: /draw
    P->>D: GET /users/@me (cached)
    P->>F: read pause (cached)
    P->>Q: publish the pixel
    P-->>B: 202 accepted
    Q->>W: push (retries, then dead-letter queue)
    W->>F: transaction: pixel and rate-limit counter
    F-->>B: real-time update (browser listener)
```

The browser does not wait for the write: it gets an acknowledgement as soon as the message is queued, and sees the
pixel when Firestore notifies its listener.

### 3.2 Drawing from Discord (`/draw`)

`/draw` takes the same path from `discord-proxy` to `pixel-events` (the same message as the web). The proxy answers
Discord in the same HTTP response ("Pixel sent at (x, y)"), so no webhook call is needed.

![A /draw from Discord](request-flow.png)

### 3.3 `/get` and `/snapshot`

```mermaid
sequenceDiagram
    participant U as Discord
    participant G as API Gateway
    participant DP as discord-proxy
    participant C as discord-command
    participant R as render-grid
    participant S as Bucket (tiles)

    U->>G: POST /discord (signed)
    G->>DP: /discord
    DP->>C: publish (command = get or snapshot)
    DP-->>U: "thinking…" (answer within 3 s)
    C->>R: push (filter get / snapshot)
    R->>S: read the tiles
    R->>U: edit the original message (image, or signed link)
```

`/get` attaches the image when it fits in a Discord message. `/snapshot` always stores a dated copy under
`snapshots/` and sends a one-hour signed link, so the copies form a history.

### 3.4 `/admin`

Same start as `/get`, but the filter sends the message to `admin-cmd`, which checks the role and runs one command
(`pause`, `resume`, `clear`, `ratelimit`). Results are written to `config/state` and `ratelimits`, then the answer is
sent through the webhook. After `clear` it publishes on `snapshot`, so the image given by `/get` is rebuilt at once
instead of after the next 5-minute pass.

### 3.5 Making the tiles (snapshots)

1. Cloud Scheduler (or `admin-cmd`) publishes on `snapshot`.
2. `create-snapshot` reads from Firestore the pixels changed since the previous pass (`updated_at`), then the last
   `/admin clear` date in `config/state`.
3. For each affected 500 × 500 block it loads the existing tile from the bucket, draws the new pixels, and writes the
   tile back (an unchanged image is not rewritten). It records where it stopped in `meta/last_snapshot.json`.

Firestore and the bucket never talk to each other: `create-snapshot` is the only link. Firestore is the live source of
truth; the tiles are a copy rebuilt from it.

### 3.6 Reading one pixel and the live display

- **One pixel**: the front calls `GET /pixel?x=&y=` through the gateway; `get-pixel` reads the document.
- **Live display**: the front's Firestore SDK listens, per 500 × 500 chunk, to the `pixels` documents of the chunks
  on screen (`where chunk in …`). It never writes to Firestore: writes always go through the gateway.

## 4. Infrastructure as code

Six Terraform stacks, one folder each under `infra/`. Each environment has its own variable file
(`<env>.tfvars`) and its own state (`backends/<env>.hcl`, in a bucket named `<project>-tfstate-eu`).

| Stack | Holds |
| --- | --- |
| `access` | Workload Identity pool and OIDC provider for GitHub, the `github-deployer` service account and its roles. Applied **by hand** (it holds the deployer's own rights). |
| `foundation` | VPC, subnet, router and NAT, a zonal private GKE cluster with a system node pool and an autoscaled runner node pool, and the Artifact Registry repository of the runner images. |
| `runners` | The GitHub Actions Runner Controller and two runner scale sets (Helm) on the runner pool: `arc-runners-<env>` (official image: plans, front tests) and `arc-runners-<env>-go` (our image with `gcc`: Go tests). |
| `serverless` | API Gateway, the functions, Pub/Sub, Firestore and its rules, the snapshot bucket, Secret Manager, Cloud Scheduler, and the per-function service accounts. |
| `frontend` | Artifact Registry, the front's service account, and the public Cloud Run service `front`. |
| `observability` | Log-based metrics, the dashboard, the alert policies, and the e-mail notification channel. |

Deployment order: `foundation`, `runners`, `serverless`, `frontend`, `observability`, then the site image. The
environments differ only by their variable files: the project identifier and the allowed browser origin (CORS).

Tunable settings (all have a default in `variable.tf`):

| Variable | Default | Meaning |
| --- | --- | --- |
| `rate_limit_per_minute` | 20 000 | Pixels per minute and per user. `/admin ratelimit` changes it for everyone or for one user. |
| `snapshot_schedule` | `*/5 * * * *` | How often the tiles are rebuilt |
| `warmer_schedule` | `*/5 * * * *` | How often the gateway is probed |
| `trace_sampling_ratio` | 1 | Share of OpenTelemetry traces kept (1 = all) |
| `admin_role_ids` | none | Discord role identifiers allowed to run `/admin` |

## 5. Design principles

- **Event-driven writes.** A pixel is acknowledged as soon as it is queued. The queue absorbs bursts (measured up to
  2 800 pixels per second without loss), retries failures, and keeps failed messages for replay.
- **Discord's 3-second limit.** The proxy answers within the limit and the real work happens later. A function that
  keeps one instance warm, and the gateway warm-up, remove the cold-start delays.
- **Ordering without locks.** Pub/Sub does not guarantee order, so a pixel is only overwritten by a message at least as
  recent as the one already written (`updated_at`).
- **One service account per function**, each allowed only what it needs: for instance `discord-proxy` may publish on
  two topics only, and only `admin-cmd` may publish on `snapshot`.
- **No secret in the repository or the state.** The Discord public key is in Secret Manager. The Discord bot token is
  never stored: it is typed once into a script to register the commands. CI authenticates with OIDC.
- **Reads from the browser are a deliberate exception.** The front listens to Firestore directly for the real-time
  display instead of polling the API; every write goes through the gateway. The security rules enforce it: `pixels`
  can be read by anyone (there is no secret in a pixel) and never written, `config/state`, `ratelimits/{user}` and
  `users/{user}` can only be read one document at a time (no listing), and everything else is closed.
- **Private bucket.** Images are never public: Discord receives the image itself or a signed, temporary link.

## 6. Where is the code

### 6.1 From a feature to its files

| Feature | Follows | Files |
| --- | --- | --- |
| Draw from the web (`POST /draw`) | gateway, `proxy`, `pixel-events`, `draw-pixel` | [`proxy/function.go`](../app/functions/proxy/function.go), [`proxy/auth.go`](../app/functions/proxy/auth.go), [`proxy/publisher.go`](../app/functions/proxy/publisher.go), [`draw_pixel/function.go`](../app/functions/draw_pixel/function.go), [`draw_pixel/store.go`](../app/functions/draw_pixel/store.go) |
| `/draw` (Discord) | gateway, `discord-proxy`, `pixel-events`, `draw-pixel` | [`proxy/discord.go`](../app/functions/proxy/discord.go) (`handleDiscordDraw`), [`proxy/publisher.go`](../app/functions/proxy/publisher.go), then the same `draw_pixel` files |
| `/get`, `/snapshot` | `discord-proxy`, `discord-command`, `render-grid` | [`proxy/discord.go`](../app/functions/proxy/discord.go) (deferred reply), [`render_grid/function.go`](../app/functions/render_grid/function.go), [`render_grid/grid.go`](../app/functions/render_grid/grid.go), [`render_grid/store.go`](../app/functions/render_grid/store.go) |
| `/admin` (`pause`, `resume`, `clear`, `ratelimit`) | `discord-proxy`, `discord-command`, `admin-cmd` | [`proxy/discord.go`](../app/functions/proxy/discord.go), [`admin_cmd/function.go`](../app/functions/admin_cmd/function.go), [`admin_cmd/admin.go`](../app/functions/admin_cmd/admin.go), [`admin_cmd/store.go`](../app/functions/admin_cmd/store.go), [`admin_cmd/snapshot.go`](../app/functions/admin_cmd/snapshot.go) |
| Rate limit | `draw-pixel` | [`draw_pixel/ratelimit.go`](../app/functions/draw_pixel/ratelimit.go), [`draw_pixel/limits.go`](../app/functions/draw_pixel/limits.go), [`draw_pixel/config.go`](../app/functions/draw_pixel/config.go) |
| Pause and clear | `admin-cmd` writes, the others read | [`admin_cmd/store.go`](../app/functions/admin_cmd/store.go), [`proxy/pause.go`](../app/functions/proxy/pause.go), [`draw_pixel/config.go`](../app/functions/draw_pixel/config.go), [`get_pixel/cleared.go`](../app/functions/get_pixel/cleared.go) |
| Read one pixel (`GET /pixel`) | gateway, `get-pixel` | [`get_pixel/function.go`](../app/functions/get_pixel/function.go), [`get_pixel/store.go`](../app/functions/get_pixel/store.go) |
| Tiles (snapshots) | Scheduler, `snapshot`, `create-snapshot` | [`create_snapshot/function.go`](../app/functions/create_snapshot/function.go), [`create_snapshot/snapshot.go`](../app/functions/create_snapshot/snapshot.go), [`create_snapshot/store.go`](../app/functions/create_snapshot/store.go) |
| Gateway definition | | [`infra/serverless/openapi/pixel-api.yaml.tftpl`](../infra/serverless/openapi/pixel-api.yaml.tftpl) |

### 6.2 Functions (`app/functions/`)

Every function is its own Go module (`go.mod`) with its tests next to the code (`*_test.go`).

**`proxy/`**: two entry points in one module, `Proxy` (web) and `DiscordProxy` (Discord).

| File | Role |
| --- | --- |
| [`function.go`](../app/functions/proxy/function.go) | `Proxy`: the `POST /draw` handler (token, validation, pause, publication) |
| [`auth.go`](../app/functions/proxy/auth.go) | Asks Discord who owns a token (`GET /users/@me`) |
| [`authcache.go`](../app/functions/proxy/authcache.go) | In-memory identity cache (5 min valid, 30 s refused), one lookup for identical concurrent requests |
| [`discord.go`](../app/functions/proxy/discord.go) | `DiscordProxy`: Ed25519 signature, parsing of the interaction, `/draw`, deferred reply for the other commands, warm-up `GET` |
| [`publisher.go`](../app/functions/proxy/publisher.go) | Pub/Sub publication (`pixel-events`, `discord-command`), connection warm-up, trace context in the message |
| [`pause.go`](../app/functions/proxy/pause.go) | Reads the global pause from `config/state` (cached) |
| [`cors.go`](../app/functions/proxy/cors.go) | Allowed origins and the pre-flight answer |
| [`palette.go`](../app/functions/proxy/palette.go) | Loads `config/palette.json` and checks colours |
| [`otel.go`](../app/functions/proxy/otel.go), [`metrics.go`](../app/functions/proxy/metrics.go), [`logger.go`](../app/functions/proxy/logger.go) | OpenTelemetry setup, custom metrics, JSON logs linked to the trace |
| [`cmd/main.go`](../app/functions/proxy/cmd/main.go) | Runs the functions locally |

**`draw_pixel/`**: the worker that writes pixels.

| File | Role |
| --- | --- |
| [`function.go`](../app/functions/draw_pixel/function.go) | The handler: Pub/Sub envelope, validation, ignore pixels older than a clear, outcomes |
| [`store.go`](../app/functions/draw_pixel/store.go) | The Firestore transactions (pixel alone, or pixel with the counter), ordering by `updated_at` |
| [`ratelimit.go`](../app/functions/draw_pixel/ratelimit.go) | The per-minute counter and how the effective limit is chosen |
| [`limits.go`](../app/functions/draw_pixel/limits.go) | Reads a user's limit (10 s cache); "unlimited" from 20 000 per minute |
| [`config.go`](../app/functions/draw_pixel/config.go) | Reads `config/state` (clear date, global limit), cached |
| [`users.go`](../app/functions/draw_pixel/users.go) | Writes `users/{id}` (the author's Discord name and avatar) when they change, newer-only |
| [`palette.go`](../app/functions/draw_pixel/palette.go), [`otel.go`](../app/functions/draw_pixel/otel.go), [`metrics.go`](../app/functions/draw_pixel/metrics.go), [`logger.go`](../app/functions/draw_pixel/logger.go) | Palette, telemetry, metrics (outcomes, queue latency), logs |

**`admin_cmd/`**: the `/admin` worker.

| File | Role |
| --- | --- |
| [`function.go`](../app/functions/admin_cmd/function.go) | The handler: runs `pause`, `resume`, `clear` or `ratelimit` and builds the answer |
| [`admin.go`](../app/functions/admin_cmd/admin.go) | Reads the sub-command and its options, checks the caller's role against `ADMIN_ROLE_IDS` |
| [`store.go`](../app/functions/admin_cmd/store.go) | Writes `config/state` and `ratelimits/{user}`, only when the order is newer than the one stored |
| [`snapshot.go`](../app/functions/admin_cmd/snapshot.go) | Publishes on the `snapshot` topic after a clear |
| [`discord.go`](../app/functions/admin_cmd/discord.go) | Edits the original Discord message (webhook) |

**`get_pixel/`**: [`function.go`](../app/functions/get_pixel/function.go) (the `GET /pixel` handler),
[`store.go`](../app/functions/get_pixel/store.go) (reads the pixel), [`cleared.go`](../app/functions/get_pixel/cleared.go)
(the last clear date, cached), [`cors.go`](../app/functions/get_pixel/cors.go), [`palette.go`](../app/functions/get_pixel/palette.go).

**`render_grid/`**: [`function.go`](../app/functions/render_grid/function.go) (the handler and the choice between
attachment and link), [`grid.go`](../app/functions/render_grid/grid.go) (assembles the tiles into one image),
[`store.go`](../app/functions/render_grid/store.go) (reads and writes the bucket, signs the links),
[`discord.go`](../app/functions/render_grid/discord.go) (edits the Discord message).

**`create_snapshot/`**: [`function.go`](../app/functions/create_snapshot/function.go) (the handler),
[`snapshot.go`](../app/functions/create_snapshot/snapshot.go) (the algorithm: which tiles changed, drawing pixels onto a tile),
[`store.go`](../app/functions/create_snapshot/store.go) (the Firestore source and the bucket).

The shared colour palette is [`config/palette.json`](../config/palette.json), copied into each function's settings by Terraform.

### 6.3 Front (`app/frontend/`)

A Vite and React app, served by nginx in a container ([`Dockerfile`](../app/frontend/Dockerfile),
[`nginx.conf`](../app/frontend/nginx.conf)). Its main folders under `src/`: `auth/` (Discord OAuth2), `data/` (the Firestore
listener, per chunk), `draw/` (the brush, the draw queue, the call to `POST /draw`), `engine/` (WebGL rendering and camera),
`components/` and `hooks/` (the interface). Settings such as the gateway address come from `config.ts` and `VITE_*` variables
set at build time.

### 6.4 Infrastructure (`infra/`)

| Path | Holds |
| --- | --- |
| [`infra/serverless/main.tf`](../infra/serverless/main.tf) | The gateway, `proxy`, `discord-proxy`, `get-pixel`, and their permissions |
| [`infra/serverless/workers.tf`](../infra/serverless/workers.tf) | `draw-pixel` and `admin-cmd` |
| [`infra/serverless/messaging.tf`](../infra/serverless/messaging.tf) | `pixel-events` and `discord-command`: topics, subscriptions, filters, dead-letter queues |
| [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf) | The bucket, the `snapshot` topic, `create-snapshot`, `render-grid`, the 5-minute Scheduler job |
| [`infra/serverless/warmer.tf`](../infra/serverless/warmer.tf) | The gateway warm-up job |
| [`infra/serverless/firestore.tf`](../infra/serverless/firestore.tf) | The database, its index and its security rules |
| [`infra/serverless/secrets.tf`](../infra/serverless/secrets.tf), [`apis.tf`](../infra/serverless/apis.tf) | The Discord public key secret, the enabled APIs |
| [`infra/serverless/modules/function/`](../infra/serverless/modules/function) | The shared module: function, service account, telemetry roles |
| [`infra/serverless/variable.tf`](../infra/serverless/variable.tf), `dev.tfvars`, `prd.tfvars` | Variables and per-environment values |
| `infra/access/`, `foundation/`, `runners/`, `frontend/`, `observability/` | The other stacks (see section 4) |

### 6.5 Scripts, pipelines and configuration

| Path | Role |
| --- | --- |
| [`scripts/register_discord_commands.sh`](../scripts/register_discord_commands.sh) | Registers the slash commands in Discord (the bot token is typed in, never stored) |
| [`scripts/new_env.sh`](../scripts/new_env.sh), [`bootstrap_env.sh`](../scripts/bootstrap_env.sh) | Create a new environment and prepare its state bucket and access |
| [`scripts/deploy_site.sh`](../scripts/deploy_site.sh) | Builds and deploys the front image |
| [`scripts/build_runner_image.sh`](../scripts/build_runner_image.sh) | Builds, checks and pushes the Go runner image when its Dockerfile changed |
| [`scripts/load_test.py`](../scripts/load_test.py) | Load tests (queue and HTTP paths), with a clean-up mode |
| [`scripts/scale_test.py`](../scripts/scale_test.py), [`smoke_test.py`](../scripts/smoke_test.py) | Scalability test by steps with a verdict, and a read-only health check of an environment |
| [`scripts/replay_dlq.py`](../scripts/replay_dlq.py) | Replays messages from a dead-letter queue |
| [`.github/workflows/`](../.github/workflows) | `terraform-pr` (plans), `terraform-deploy` (release to `prd`), `terraform-deploy-dev`, `terraform-destroy`, `deploy-site`, `tests` (Go and front), `load-runners`, `smoke-test`, `runners-cluster` (suspend / resume the runners cluster) |

## 7. Related documents

- [API and Discord commands](api.md): the routes, the authentication and the commands.
- [Storage](storage.md): Firestore, the bucket and the other stores.
- [Deployment](deployment.md): the stacks, the pipelines and the release.
- [Security](security.md): who can do what, and where the secrets are.
- [Observability and performance](observability.md): logs, traces, metrics, alerts and load tests.
- [Operations](operations.md): what to do when something breaks.
- [Design decisions](decisions.md): why it is built this way.
- [Development conventions](dev-conventions.md): branches, commits, pull requests, releases.
- [Runner scaling demo](scaling-demo.md): node autoscaling of the CI runners.

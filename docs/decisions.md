# Design decisions

Why the system is built the way it is. Each entry gives the **problem**, the **choice**, the **reason** (with a measure when
there is one), and **what it costs**. They are the answers to the questions "why not simply…?". The components themselves
are in the [architecture](architecture.md).

| # | Decision |
| --- | --- |
| 1 | Writes are asynchronous: accepted, queued, then written |
| 2 | Two proxies, one for the web and one for Discord |
| 3 | One `discord-command` topic with filtered subscriptions |
| 4 | Order by publication time, not by delivery order |
| 5 | The front reads Firestore directly |
| 6 | The rate limit is a per-user counter, switched off above 20 000 per minute |
| 7 | Images are tiles, rebuilt every 5 minutes into a private bucket |
| 8 | Discord replies are deferred, with a webhook |
| 9 | A cache of the Discord identity |
| 10 | Warm instances and 40 requests per instance |
| 11 | The gateway is warmed, not bypassed |
| 12 | `/admin clear` and `/admin pause` are state, not deletion |
| 13 | Terraform: six stacks, one folder each, `access` by hand |
| 14 | Releases by signed tag with a manual approval; `dev` is a sandbox |
| 15 | Identity: OIDC for the pipelines and one service account per function |
| 16 | OpenTelemetry sent straight to Google, with the trace carried in the message |
| 17 | Monitoring with Google's own services, as code |
| 18 | The front is a container on Cloud Run |
| 19 | The API key is public; the Discord token is the real identity |
| 20 | Plans and tests on our runners, applies on GitHub's; two kinds of runners |
| 21 | Accepted gaps |

## 1. Writes are asynchronous: accepted, queued, then written

**Problem.** Discord gives 3 seconds to answer; a brush stroke sends one pixel per request; bursts come in waves.

**Choice.** The proxy checks the request, publishes it on `pixel-events`, and answers `202`. A worker (`draw-pixel`) writes it
a moment later, from the queue.

**Why.** The user never waits for the database. The queue absorbs bursts (measured up to 2 800 pixels per second with no loss,
the oldest message waiting 35 s at 150 000 in a burst), retries failures (10 attempts), and keeps what still fails in a
dead-letter queue that can be replayed. The workers scale on their own.

**Cost.** `202` means "accepted", not "drawn". A pixel can still be dropped later by the rate limit, and the client is not
told. The front shows the result when Firestore notifies it.

*Files:* [`proxy/function.go`](../app/functions/proxy/function.go), [`draw_pixel/function.go`](../app/functions/draw_pixel/function.go), [`infra/serverless/messaging.tf`](../infra/serverless/messaging.tf).

## 2. Two proxies, one for the web and one for Discord

**Problem.** The two entry points do not authenticate the same way (a Discord access token, against a signed Discord
request) and do not answer the same way.

**Choice.** The same Go package has two entry points, deployed as two functions: `proxy` and `discord-proxy`.

**Why.** Each one gets its own service account, its own permissions and its own scaling. `discord-proxy` is the only one that
reads the Discord public key and may publish on `discord-command`. One compromised or misconfigured entry cannot do what the
other can. The code shared between them (palette, validation, publishing) is written once.

**Cost.** Two functions to keep warm and to monitor.

*Files:* [`proxy/function.go`](../app/functions/proxy/function.go), [`proxy/discord.go`](../app/functions/proxy/discord.go), [`infra/serverless/main.tf`](../infra/serverless/main.tf).

## 3. One `discord-command` topic with filtered subscriptions

**Problem.** `/admin`, `/get` and `/snapshot` all come from Discord but go to different workers.

**Choice.** A single topic, with the command name in a message attribute, and one subscription per worker, each with a
filter (`command = "admin"`, or `get` / `snapshot`).

**Why.** One publisher, one set of permissions, one dead-letter policy. A new command is a new filter, not a new topic. Pub/Sub
does the routing, so the proxy does not need to know the workers.

**Cost.** A filter that is wrong sends a message nowhere: the filters are in Terraform and are visible in the diagram.

*Files:* [`infra/serverless/messaging.tf`](../infra/serverless/messaging.tf), [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf).

## 4. Order by publication time, not by delivery order

**Problem.** Pub/Sub does not guarantee the order of delivery, and failed messages are retried or replayed later. If two
people draw on the same pixel, the older message must not win.

**Choice.** The `updated_at` of a pixel is the **publication time of the message**, and a message only overwrites a pixel that
is not newer (inside a Firestore transaction). A replayed message carries its original time in `original_publish_time`. The
same idea orders the `/admin` commands.

**Why.** It gives a correct result without ordering keys (which would limit the parallelism of the workers), and it makes
replays safe: a replayed pixel can never undo a newer one.

**Cost.** A transaction (read then write) for every pixel, and a little more work in each function.

*Files:* [`draw_pixel/store.go`](../app/functions/draw_pixel/store.go), [`draw_pixel/function.go`](../app/functions/draw_pixel/function.go) (`eventTime`), [`admin_cmd/store.go`](../app/functions/admin_cmd/store.go) (`setIfNewer`).

## 5. The front reads Firestore directly

**Problem.** The front must show other people's pixels in real time on a very large grid.

**Choice.** The browser listens to Firestore (per chunk of 500 × 500), **read-only** by the security rules. Every write goes through
the gateway.

**Why.** Firestore pushes changes to the browser, so there is no polling and no server to keep connections open. Chunks keep the
listener small. The rules make it safe: no write, no listing of the private documents.

**Cost.** The browser talks to the database without the gateway for **reads**. The subject says that "all public entry points go
through an API Gateway"; whether a read-only Firestore listener counts as one is a question for the course staff. A large chunk is
also slow to load (an open problem, see [observability.md](observability.md#the-fronts-slow-navigation)).

*Files:* [`infra/serverless/firestore.tf`](../infra/serverless/firestore.tf), [`app/frontend/src/data/FirestorePixelSource.ts`](../app/frontend/src/data/FirestorePixelSource.ts).

## 6. The rate limit is a per-user counter, switched off above 20 000 per minute

**Problem.** The course asks for a limit per user. A brush stroke is one request per pixel, so the course's example of 20 per
minute is crossed in a second.

**Choice.** A counter per user and per minute, written in the **same transaction** as the pixel, with a default of 20 000 and an
`/admin ratelimit` command to change it for everyone or for one person. From 20 000 per minute upward the counter is not written at
all.

**Why.** Measured: one very active user made every transaction fight for the same document, and **93 % of the transactions
aborted** (40 pixels per second, 15 % of the pixels sent to the dead-letter queue). Without the counter the same test ran at
**1 192 pixels per second** with no loss. The limit is read outside the transaction and kept 10 seconds per instance.

**Cost.** Above 20 000 there is no limit at all. A change takes up to 10 seconds. A pixel over the limit is dropped without feedback.

*Files:* [`draw_pixel/ratelimit.go`](../app/functions/draw_pixel/ratelimit.go), [`draw_pixel/limits.go`](../app/functions/draw_pixel/limits.go), [`draw_pixel/store.go`](../app/functions/draw_pixel/store.go).

## 7. Images are tiles, rebuilt every 5 minutes into a private bucket

**Problem.** `/get` must show a 10 000 × 10 000 grid. Reading every pixel from Firestore on each command would be slow and costly.

**Choice.** `create-snapshot` keeps one PNG per 500 × 500 chunk in a private bucket, redrawing only the chunks that changed
(from the pixels changed since the last pass). `/get` and `/snapshot` read these tiles. `/snapshot` keeps a dated copy and
sends a one-hour signed link.

**Why.** A command costs a few reads of images, not a million reads of documents. A tile is cheap to store (paletted, compressed).
The tiles are a **copy**: if they are lost, a full rebuild from Firestore restores them. The bucket is never public, and the signed
link is made without any private key.

**Cost.** Images are up to 5 minutes behind the database. One instance of `create-snapshot` runs at a time.

*Files:* [`create_snapshot/snapshot.go`](../app/functions/create_snapshot/snapshot.go), [`render_grid/function.go`](../app/functions/render_grid/function.go), [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf).

## 8. Discord replies are deferred, with a webhook

**Problem.** Making an image or applying an admin command takes longer than 3 seconds.

**Choice.** `/draw` answers at once. The other commands get a "thinking…" answer, go through a queue, and the worker **edits the
original message** later through Discord's webhook (valid 15 minutes).

**Why.** It is the mechanism Discord provides for slow work. The queue gives retries, and after the last attempt the user is
told that the command may not have been applied, instead of seeing a message stuck on "thinking…".

**Cost.** An outgoing call from the workers to Discord (the dotted red line of the diagram), which does not go through the gateway.

*Files:* [`proxy/discord.go`](../app/functions/proxy/discord.go), [`render_grid/discord.go`](../app/functions/render_grid/discord.go), [`admin_cmd/discord.go`](../app/functions/admin_cmd/discord.go).

## 9. A cache of the Discord identity

**Problem.** The proxy asked Discord who owns the token for every pixel: a 25-pixel stroke made 25 calls.

**Choice.** An in-memory cache keyed by a **hash** of the token: 5 minutes when valid, 30 seconds when refused, a failure never cached,
and a single call at a time for identical concurrent requests.

**Why.** Far fewer calls to Discord (the metric `auth.cache` counts hits, misses, refusals and coalesced calls), so less latency and
less risk of being limited by Discord. The token itself is not kept.

**Cost.** A token revoked at Discord is still accepted for up to 5 minutes.

*Files:* [`proxy/authcache.go`](../app/functions/proxy/authcache.go), [`proxy/auth.go`](../app/functions/proxy/auth.go).

## 10. Warm instances and 40 requests per instance

**Problem.** With one request per instance, Cloud Run refused requests that waited for a free instance (up to 1 494 errors per
minute in the first load test), and a cold start can exceed Discord's 3 seconds.

**Choice.** 40 concurrent requests per instance (1 vCPU, 512 MB) for the proxies, `draw-pixel` and `get-pixel`, and **one warm
instance** (`min_instances = 1`) for the proxies and `draw-pixel`.

**Why.** Measured: 10 000 pixels went from 46.8 s to 19.0 s, and the errors from 1 494 per minute to none. The code is safe for
concurrent use (locks, tests with the race detector).

**Cost.** Three instances are billed all the time. The other functions scale to zero.

*Files:* [`infra/serverless/main.tf`](../infra/serverless/main.tf), [`infra/serverless/workers.tf`](../infra/serverless/workers.tf).

## 11. The gateway is warmed, not bypassed

**Problem.** After about 40 minutes without traffic, the first call to the gateway took **3.0 s** (against 0.1 s once warm): Discord
showed "The application did not respond". API Gateway has no minimum-instance setting.

**Choice.** A Cloud Scheduler job calls `GET /discord` every 5 minutes. The alternative, pointing Discord straight at the Cloud
Run function, was **not taken**.

**Why.** The subject asks that Discord's interaction endpoint points at the API Gateway and that every command goes through it, so the
function is reachable only through it (invoker permission restricted to the gateway's account). Warming keeps that rule. After the probe was in place, a first command after a 37-minute
pause reached the proxy in 108 ms.

**Cost.** A few cents a month, and a palliative: it keeps one gateway instance awake, not all of them. It was verified once.
Going direct to the function would remove the problem, at the price of leaving the gateway out of the Discord path.

*Files:* [`infra/serverless/warmer.tf`](../infra/serverless/warmer.tf), [`proxy/discord.go`](../app/functions/proxy/discord.go).

## 12. `/admin clear` and `/admin pause` are state, not deletion

**Problem.** Erasing 100 million possible documents is slow, and a deletion cannot be undone.

**Choice.** `clear` writes a date in `config/state`; every reader treats a pixel older than that date as empty, and a worker ignores a
queued pixel published before it. `pause` is a flag that the proxies read (cached for a few seconds).

**Why.** Instant, and idempotent: a retried or replayed command changes nothing, because each setting carries the time of its
command and is only overwritten by a newer one.

**Cost.** Old documents stay in Firestore. Readers must all apply the same rule (the front, `get-pixel`, `create-snapshot`,
`draw-pixel`). A pause does not stop pixels already in the queue.

*Files:* [`admin_cmd/store.go`](../app/functions/admin_cmd/store.go), [`draw_pixel/config.go`](../app/functions/draw_pixel/config.go), [`proxy/pause.go`](../app/functions/proxy/pause.go).

## 13. Terraform: six stacks, one folder each, `access` by hand

**Problem.** One large state would make every change risky, slow, and impossible to share between parts of the team.

**Choice.** Six stacks (`access`, `foundation`, `runners`, `serverless`, `frontend`, `observability`), each with its own state and its own
`<env>.tfvars`, applied in that order. `access`, which holds the deployer's own rights, is applied by hand.

**Why.** A change in one stack cannot touch another. An environment is a set of variable files, so `dev` and `prd` have the same
resources, and a new one comes from two scripts. The deployer cannot change its own permissions.

**Cost.** An order to respect on a new environment, and a manual step for `access` (for instance new roles must be applied before the
release that needs them).

*Files:* [`infra/`](../infra), [`scripts/new_env.sh`](../scripts/new_env.sh), [`scripts/bootstrap_env.sh`](../scripts/bootstrap_env.sh).

## 14. Releases by signed tag with a manual approval; `dev` is a sandbox

**Problem.** `prd` is the environment that is graded: it must never change by accident, and `dev` must stay free for tests.

**Choice.** `prd` changes only by a **signed tag on `main`**, after a release pull request, and the release waits for **one approval**
of the reviewers: all the stacks and the site are one job, because GitHub asks for an approval per job bound to the environment.
`dev` is deployed by hand from any branch.

**Why.** Every change to `prd` has an author, a plan that was read, and an approval. A tag on a commit that is not on `main` is
refused. Testing on `dev` goes through the same pipeline as a release.

**Cost.** A release is slow and needs a person. The approval covers the whole release: the plans are read in the release pull
request, not stack by stack (with one job per stack, it took six approvals). There is no automatic rollback: a bad release is
fixed by a new release.

*Files:* [`.github/workflows/terraform-deploy.yml`](../.github/workflows/terraform-deploy.yml), [`.github/workflows/terraform-deploy-dev.yml`](../.github/workflows/terraform-deploy-dev.yml), [`dev-conventions.md`](dev-conventions.md).

## 15. Identity: OIDC for the pipelines and one service account per function

**Problem.** A long-lived cloud key in GitHub, or a function able to do everything, would be a single point of compromise.

**Choice.** The pipelines authenticate with **OIDC** (Workload Identity Federation), as an account that only this repository can use. Each
function has its **own service account** with only the roles it needs, and the functions are callable only by the gateway or by Pub/Sub.

**Why.** There is no key to leak. The matrix of rights shows what each function can do: `render-grid` cannot read the database, the
proxies can only publish, only two functions can write Firestore.

**Cost.** More Terraform to write, and the deployer holds a broad role (`projectIamAdmin`) because it creates these accounts' bindings.

*Files:* [`infra/access/main.tf`](../infra/access/main.tf), [`infra/serverless/modules/function/main.tf`](../infra/serverless/modules/function/main.tf), [`security.md`](security.md).

## 16. OpenTelemetry sent straight to Google, with the trace carried in the message

**Problem.** The course asks for tracing. A request crosses the proxy, a queue and a worker, and the queue does not forward HTTP headers.

**Choice.** OpenTelemetry in the three functions of the path, exported in OTLP **directly** to Google's telemetry endpoint (no
collector to run). The proxy writes the trace context (`traceparent`) in the **attributes of the Pub/Sub message**, and the worker
reads it back.

**Why.** One trace from the proxy to the Firestore write, and a log line linked to its trace. Google's older exporters are deprecated
and a collector would be one more thing to deploy. The share of traces kept is a variable.

**Cost.** Only three functions are instrumented; the gateway span is not linked to ours. The first deployment showed that Google
requires the attribute `gcp.project_id`, which the standard detector does not set (the code sets it).

*Files:* [`proxy/otel.go`](../app/functions/proxy/otel.go), [`proxy/publisher.go`](../app/functions/proxy/publisher.go), [`draw_pixel/function.go`](../app/functions/draw_pixel/function.go), [`observability.md`](observability.md).

## 17. Monitoring with Google's own services, as code

**Problem.** The course asks for monitoring, logging, alerting and a way to show the scaling, on a team with limited time.

**Choice.** Cloud Monitoring and Cloud Logging, configured by Terraform (`infra/observability`): a dashboard, six alert policies with their
instructions inside, and metrics drawn from the logs. No Prometheus or Grafana to run.

**Why.** Nothing to host or patch; the Cloud Run, Pub/Sub, Firestore and GKE metrics already exist. The dashboard and the alerts are
reviewed and deployed like the rest.

**Cost.** Metrics are 2 to 3 minutes late. A brand-new log metric is not known to the alert that uses it for about 10 minutes, so a first
deployment can fail once. The alerts have never been fired for real.

*Files:* [`infra/observability/`](../infra/observability), [`observability.md`](observability.md).

## 18. The front is a container on Cloud Run

**Problem.** The front must be served serverlessly.

**Choice.** A Vite and React build, served by nginx in a container on Cloud Run, with one image per environment. A first version used Firebase
Hosting; it was replaced (the Terraform keeps a note about it) so that everything stays inside the Google Cloud project.

**Why.** Everything stays inside the Google Cloud project, deployed by the same pipelines (the image is built by a script that the CI and
a person both run), with no second platform to set up.

**Cost.** The address of the gateway and the key are built into the image, so an environment needs its own build. The front scales to zero
by default, so the first visit can wait a moment.

*Files:* [`app/frontend/Dockerfile`](../app/frontend/Dockerfile), [`infra/frontend/main.tf`](../infra/frontend/main.tf), [`scripts/deploy_site.sh`](../scripts/deploy_site.sh).

## 19. The API key is public; the Discord token is the real identity

**Problem.** A browser app cannot keep a secret.

**Choice.** The API key is built into the front and restricted to this API. What identifies a person is the **Discord access token**, checked
by the server on every draw, and what limits a person is the rate limit.

**Why.** Putting a secret in the page would only give a false sense of security. The key still filters traffic that does not know it.

**Cost.** The key can be read by anybody and reused. See the open question in [security.md](security.md#7-known-limits-and-accepted-risks).

*Files:* [`infra/serverless/main.tf`](../infra/serverless/main.tf) (`google_apikeys_key.pixel`), [`proxy/auth.go`](../app/functions/proxy/auth.go).

## 20. Plans and tests on our runners, applies on GitHub's; two kinds of runners

**Problem.** The cluster's runners are Spot nodes that scale from zero, and the cluster is itself created by the pipelines. Not every job
can, or should, run there. And `go test -race` needs a C compiler that the official runner image does not ship.

**Choice.** The jobs that change nothing run on our runners: the Terraform **plans** and the **tests** (Go and front). The **applies**,
the destroy, the site and the runner image build run on GitHub's runners. Two scale sets share the runner node pool:

| Scale set (`runs-on`) | Image | Pod | Jobs |
| --- | --- | --- | --- |
| `arc-runners-<env>` | the official runner image, version pinned | 700m CPU, 2 per node | plans, front tests, load demo |
| `arc-runners-<env>-go` | ours: the official image plus `gcc` | 1.4 CPU, 1 per node | Go tests with `-race` |

The image's Dockerfile holds the runner version for both, and its tag is a hash of the Dockerfile: the runners stack's job builds it
only when the Dockerfile changed, checks it, and pushes it to Artifact Registry before the plan.

**Why.** A plan or a test cut by a Spot preemption is simply re-run. An apply cut in the middle leaves a half-applied stack and a
stuck state lock, `foundation` and `runners` create, change or delete the cluster the job would run on, and a broken cluster must not
block a release. Building an image inside a pod would need Docker-in-Docker (privileged pods). Two scale sets rather than one image
for all: a broken custom image only stops the Go tests, never the plans, and each kind of job gets the pod size it needs (`-race` is
CPU and memory heavy).

**Cost.** One more image to keep up to date: GitHub stops sending jobs to a runner 30 days after a newer runner release, so the
version in the Dockerfile must follow. Two listeners always on (on the one system node, which the *Runners cluster* workflow can
turn off when nobody works: queued jobs then wait for the resume), and a first job that waits 1 to 2 minutes for a node. The
repository variables `RUNNER_*` switch any of these jobs back to GitHub's runners.

*Files:* [`infra/runners/main.tf`](../infra/runners/main.tf), [`infra/runners/image/Dockerfile`](../infra/runners/image/Dockerfile), [`scripts/build_runner_image.sh`](../scripts/build_runner_image.sh), [`infra/foundation/registry.tf`](../infra/foundation/registry.tf), [`tests.yml`](../.github/workflows/tests.yml).

## 21. Accepted gaps

Choices that were made by lack of time, and that a reader should know about:

| Gap | Consequence |
| --- | --- |
| No backup or export of Firestore | the pixels exist only there |
| The budget alert waits for a billing role | until it is granted, cost control rests on scale limits and the `observability` plan fails |
| One Discord application for `dev` and `prd` | one interaction URL, one set of administrator roles |
| The signature check does not reject old timestamps | a captured request could be replayed |
| Four of the seven functions are not traced | only the path of a pixel is |
| The front loads a large chunk slowly | the fix (serve the tiles) is planned, not done |

Each one is described where it matters: [storage.md](storage.md), [security.md](security.md), [observability.md](observability.md).

## Related documents

- [Architecture](architecture.md): the components and the flows.
- [Observability and performance](observability.md): the measures quoted above.
- [Security](security.md): the choices about identity and secrets, with their limits.

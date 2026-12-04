# Observability and performance

How to see what the system is doing (logs, traces, metrics, dashboard, alerts), and what was measured about its speed and
its scaling. The monitoring is code (`infra/observability`) and the instrumentation is in the functions. This document says
what was **measured**, what was **fixed**, and what is **not proven**.

## 1. Where to look

| I want to… | Use |
| --- | --- |
| follow one request from the gateway to the database | **Cloud Trace** (Trace Explorer), or the logs with its `correlation_id` |
| read what a function wrote | **Cloud Logging** (Logs Explorer) |
| see load, latency, instances, queues at a glance | the dashboard **Pixel canvas : vue d'ensemble** (Cloud Monitoring) |
| find out how long a pixel takes from the queue to the database | the metric `pixel.queue_latency` |
| be warned of a problem | the six alert policies (e-mail) |
| check that the system scales | the load test (section 7) |

Three signals, three tools, one thread: the `correlation_id` and the trace identifier are written in the logs, so a log
line can be opened from its trace and the other way round.

## 2. Logs

Every function writes **one JSON object per line** on its standard output; Cloud Run sends it to Cloud Logging. The
fields that matter:

| Field | Meaning |
| --- | --- |
| `severity`, `message` | the level (`INFO`, `WARNING`, `ERROR`) and the text, read by Cloud Logging |
| `correlation_id` | the identifier of the request, returned to the client in `X-Correlation-Id`, kept through the queue |
| `message_id` | the Pub/Sub message, in the workers |
| `user_id`, `x`, `y` | who drew, and where |
| `logging.googleapis.com/trace`, `…/spanId` | the trace of the request (Cloud Logging turns them into a link) |

**Useful queries** (in Logs Explorer, or `gcloud logging read '<query>' --project <project> --limit 20`):

```text
jsonPayload.correlation_id="<id>"                                  follow one request through every function
resource.type="cloud_run_revision" severity>=ERROR                 every error
resource.labels.service_name="draw-pixel" severity>=WARNING        problems in one function
jsonPayload.message="pixel abandonné : limite de débit"            pixels dropped by the rate limit
jsonPayload.message="interaction reçue"                            Discord commands, with arrival_delay_ms
```

The messages of the code are in French. `interaction reçue` carries `arrival_delay_ms`: the time between the creation of
the Discord interaction and its arrival at the proxy, which is how a slow Discord call was explained (see section 7.4).

**Metrics drawn from the logs** (created by Terraform, [`metrics.tf`](../infra/observability/metrics.tf)):

| Metric | Counts |
| --- | --- |
| `pixels_rate_limited` | pixels dropped by the rate limit (`draw-pixel`) |
| `application_errors` | log lines of level `ERROR` or above, per service |
| `snapshot_failures` | failed passes of `create-snapshot` |

## 3. Traces

### 3.1 What is traced

The three functions on the path of a pixel are instrumented with **OpenTelemetry**: `proxy`, `discord-proxy` and
`draw-pixel`. The other four (`get-pixel`, `admin-cmd`, `render-grid`, `create-snapshot`) are not instrumented yet; they
only have logs and the platform's metrics.

The trace **crosses the queue**. Pub/Sub does not forward HTTP headers, so the proxy writes the trace context (the W3C
`traceparent`) in the **attributes of the message**, and `draw-pixel` reads it back: both sides appear in one trace.

| Span | Made by | Kind | Attributes |
| --- | --- | --- | --- |
| `POST /` (the HTTP request) | `proxy`, `discord-proxy` | server | HTTP method, status, duration |
| `pixel-events publish`, `discord-command publish` | the proxies | producer | `messaging.system`, topic |
| `pixel-events process` | `draw-pixel` | consumer | `messaging.message.id`, `correlation.id`, `pixel.x`, `pixel.y`, `pixel.color`, **`pixel.outcome`** |
| `firestore save pixel` | `draw-pixel` | internal | `pixel.counted` (was the user's counter written?) |
| Firestore calls (`BatchGetDocuments`, `BeginTransaction`, `Commit`) | the Firestore client | client | made automatically |

`pixel.outcome` is one of `written`, `rate_limited`, `invalid`, `error`, `cleared` (a pixel published before a clear). A
failure marks the span as an error and records the exception.

### 3.2 An example

A `/draw` from Discord on `dev`, as seen in Cloud Trace (times from the start of the request):

| Start | Span | Duration |
| --- | --- | --- |
| +0 ms | `/discord` (the gateway) | 129 ms |
| +26 ms | `POST /` in `discord-proxy` | 98 ms |
| +27 ms | `pixel-events publish` | 98 ms |
| +190 ms | `pixel-events process` in `draw-pixel` | 203 ms |
| +190 ms | `firestore save pixel` | 203 ms |
| inside it | the Firestore read, then the transaction (begin, read, commit) | |

Reading it: the user gets his answer after about 0.13 s (the gateway span); the pixel is in the database about 0.4 s after
the request. The gap between the publish and the processing is the queue.

### 3.3 Reading the Trace Explorer

- The **top chart** is a heat map: time across, duration up, a brighter cell means more spans. The **table** below lists
  the spans; sort by *Start date* to find a recent request, and open a row to see the whole trace.
- Spans **without a service name** (`/`, `/discord`, `/pixel`, `/_apigateway/_warmup`) are produced by Google at the
  gateway or Cloud Run, not by our code. The gateway span is **not linked** to our spans: a trace starts again in the proxy.
- A span `/_apigateway/_warmup` of about 3 s is a gateway instance starting (see 7.4).
- Traces take **a few minutes** to show up.

### 3.4 How it is sent

- OTLP over gRPC to `telemetry.googleapis.com:443`, authenticated with the function's own identity (role
  `roles/telemetry.writer`). Spans are sent every 2 seconds, metrics every 30 seconds.
- The resource must carry **`gcp.project_id`**: without it Google refuses everything ("Resource is missing required
  attribute"). It is set by the code in `otel.go`.
- **Sampling**: the share of traces kept is the variable `trace_sampling_ratio` (default `1`: all of them), applied at the
  start of a trace and followed by the rest of it (a trace is kept or dropped as a whole).
- Telemetry is off when `GCP_PROJECT` is empty (tests, local runs) or `OTEL_ENABLED=false`.
- **Cloud Trace storage must be enabled once per project** (a click in the console). Without it traces are refused.

## 4. Metrics

### 4.1 From the platform (nothing to code)

Cloud Run (requests, latency, instances, CPU), Pub/Sub (backlog, age of the oldest message, dead-letter), Firestore
(requests by method and response), GKE (nodes, pods). The platform publishes points with **2 to 3 minutes of delay**.

### 4.2 From the code (OpenTelemetry)

They are in Cloud Monitoring under the prefix `prometheus.googleapis.com/`, with the type of the instrument at the end.

| Metric | Type | Made by | Meaning |
| --- | --- | --- | --- |
| `pixel.processed` | counter | `draw-pixel` | messages handled, by `outcome` (`written`, `rate_limited`, `invalid`, `error`, `cleared`) |
| `pixel.queue_latency` | histogram (seconds) | `draw-pixel` | from the publication by the proxy to the write: **the real latency of a pixel** |
| `pixel.write_duration` | histogram (seconds) | `draw-pixel` | the Firestore write alone |
| `pixel.limit_reads` | counter | `draw-pixel` | reads of a user's limit that missed the cache |
| `auth.cache` | counter | `proxy` | Discord identity lookups, by `result`: `hit`, `miss`, `refused`, `coalesced` |
| `pubsub.publish_duration` | histogram (seconds) | the proxies | time to publish, by topic |
| `http.server.request.duration` (and the two body sizes) | histogram | the proxies | standard HTTP server measures |
| `rpc.client.call.duration` | histogram | the functions that call Firestore | the duration of the gRPC calls to Firestore |

The metric `discord.commands` is **declared** in [`proxy/metrics.go`](../app/functions/proxy/metrics.go) but nothing records it yet.

## 5. The dashboard

**Pixel canvas : vue d'ensemble** (28 elements, one per environment, in Cloud Monitoring, Dashboards).

| Section | What it shows |
| --- | --- |
| Application serverless | requests per second, 5xx, latency p50 and p95, instances (the scaling), container CPU, per service |
| Queues (Pub/Sub) | messages waiting, age of the oldest message, dead-letter messages, messages published |
| Data and business | Firestore requests by method and by response (`ABORTED` means contention), pixels dropped by the rate limit, application errors |
| Cluster and runners | CPU and memory per node, number of nodes and pods, the GitHub runner pods, restarts |

The dashboard does not show the OpenTelemetry metrics of section 4.2 yet (they were added after it).

## 6. The alerts

Six policies, with an e-mail channel for the addresses in the variable `alert_emails` (set on `dev` and `prd`). Each policy
carries, in its own documentation, what to look at and what to do.

| Alert | Fires when |
| --- | --- |
| Pixel queue late | the oldest message waits more than 120 s, for 5 minutes |
| Dead-letter queue not empty | at least one failed message, for 1 minute |
| High 5xx rate | more than 0.05 5xx per second (about 3 a minute) on a service, for 5 minutes |
| High proxy latency | p95 above 1.5 s on `proxy` or `discord-proxy` for 5 minutes (Discord gives up at 3 s) |
| Cluster nodes saturated | CPU above 85 % for 10 minutes |
| Snapshot failures | one failed pass of `create-snapshot` |

**The six policies have never fired**: they are untested end to end. The e-mail channel itself works: the budget
alert below reached it.

### Budget alert

A monthly budget for each project (`google_billing_budget.monthly`), on the same e-mail channel: 100 on `dev`, 150 on
`prd`, in the currency of the billing account. It counts the gross cost, credits excluded, and warns at 50 %, 90 % and
100 % of the actual spend, and at 100 % of the forecast spend. It only warns: it stops nothing.

The budget lives on the billing account, shared by both projects, and is filtered on one project. Applying it needs
`roles/billing.costsManager` on that account for `github-deployer`, granted on both projects.

**Tested end to end on 2026-12-04**: the budget was created on `dev` and on `prd` by the pipeline, and the `dev` budget
fired its forecast rule the same day (e-mail "100% of budget expected to be reached", €100.00, December 2026).

## 7. Performance and scaling

### 7.1 Method

[`scripts/load_test.py`](../scripts/load_test.py) (standard library only) has three modes:

```bash
scripts/load_test.py queue --env dev --users 2000 --per-user 5      # pixels published like the proxy does
scripts/load_test.py http  --env dev --target pixel --concurrency 40 --seconds 20   # the gateway and the proxies
scripts/load_test.py cleanup --env dev                              # removes the test pixels and counters
```

The web path needs a real Discord token, so it cannot be flooded with fake users. The `queue` mode publishes directly into
Pub/Sub, which exercises the queue, `draw-pixel` and Firestore (the real bottleneck). The test pixels go to the block
`19_19` (bottom right) with users named `load-*`, and `cleanup` removes them. The script refuses `prd`. The report reads
Cloud Monitoring, which is 2 to 3 minutes late.

### 7.2 Results

**Write path (the queue, `draw-pixel`, Firestore)** (the earlier tests on 27 Nov 2026, the later ones on 30 Nov 2026):

| Test | Pixels | Time | Throughput | `draw-pixel` instances | 5xx | Dead-letter |
| --- | --- | --- | --- | --- | --- | --- |
| Before the fixes: one request per instance (27 Nov) | 10 000 (2 000 users) | 46.8 s | 214 / s | | up to **1 494 per minute** | 0 |
| After: 40 requests per instance (27 Nov) | 10 000 | 19.0 s | 526 / s | | **0** | 0 |
| One user **with** the counter (27 Nov) | 20 000 | 202 s, **85 % written** | 40 / s | | up to 10 880 per minute | **2 959** |
| One user, counter **off** (27 Nov) | 20 000 | 16.8 s, all written | **1 192 / s** | | **0** | 0 |
| Current version (30 Nov) | 10 000 (2 000 users) | 13.7 s | **728 / s** | 16 | 0 | 0 |
| Current version | 60 000 (6 000 users) | 30.5 s | **1 965 / s** | 25 | 0 | 0 |
| Current version | 150 000 (10 000 users) | 53.6 s | **2 798 / s** | 33 | 1 per minute (peak) | 0 |

- Everything was written in every recent test. At 150 000 pixels in a burst the oldest message waits **35 s** and Firestore
  aborts 164 transactions per second (retried by the worker), so the first signs of strain appear there. **A ceiling was
  not reached**: the throughput keeps rising as `draw-pixel` adds instances, so the maximum is above 2 800 pixels per second
  for this test.
- The test publishes straight into the queue. It does not cover the gateway and the proxy, which are slower, nor a human
  (who draws a few pixels a second).

**Read path and gateway** (30 Nov, 40 or 20 connections):

| Test | Requests | Result |
| --- | --- | --- |
| `GET /pixel` (one `get-pixel` instance) | 1 927 in 20 s (96 per second), all `200` | p50 285 ms, **p95 1.38 s**, p99 1.96 s |
| `POST /discord` with a bad signature | 1 399 in 15 s (93 per second), all `401` | p50 192 ms, p95 384 ms, max 1.38 s |

The slow tail of `GET /pixel` under load is **not explained**, and has no earlier measure to compare with.

### 7.3 What was fixed, and why

| # | Measured | Fix |
| --- | --- | --- |
| 1 | Cloud Run refused requests that waited for a free instance (one request per instance) | concurrency **40 requests per instance** (1 vCPU, 512 MB) for the proxies, `draw-pixel`, `get-pixel`; `draw-pixel` keeps one warm instance |
| 2 | the proxy called Discord for every pixel (a 25-pixel stroke = 25 calls) | an **identity cache**: key = hash of the token, valid 5 minutes, refused 30 seconds, failures never kept, one call at a time per token |
| 3 | pixels fell into the dead-letter queue | **10 attempts** (back-off 5 s to 2 minutes) instead of 5, and `scripts/replay_dlq.py` to replay |
| 4 | every pixel of a user updated **the same document** (the counter) in its transaction: 93 % of the transactions aborted | at **20 000 per minute and above** the counter is not written, and the limit is read outside the transaction and kept 10 s per instance |

**Replaying a dead-letter queue**: `scripts/replay_dlq.py --queue pixel --dry-run`, then without `--dry-run`. It
republishes **before** acknowledging, so nothing is lost if it stops. It refuses Discord (an interaction token lasts 15
minutes, and a replayed admin command would act twice) and refuses `prd` without a flag. A replayed message is ordered by
its **original publication time** (`original_publish_time`), so it never overwrites a pixel drawn since.

### 7.4 Latency of the first Discord command

A first `/draw` after a pause could fail with "The application did not respond". The proxy answered in 0.1 s, so the delay
was before it. The proxy now logs `arrival_delay_ms` (from the Discord snowflake of the interaction), and a trace showed a
**2 775 ms** delay at arrival.

| Idle time before a call to the gateway | First call |
| --- | --- |
| 10 minutes | 0.18 s |
| **40 minutes** | **3.02 s** (the second call: 0.11 s) |

API Gateway has no minimum instance, so it goes to sleep and takes about 3 s to wake up (seen as `/_apigateway/_warmup` of
3.4 s). The fix is the **warm-up probe**: Cloud Scheduler calls `GET /discord` every 5 minutes. After 37 minutes without a
command, a `/draw` arrived with `arrival_delay_ms` of **108** and the gateway span lasted 0.129 s. This is **one successful
test**; it does not prove that a second gateway instance cannot be cold when two commands arrive together.

### 7.5 Showing the scaling

1. Open the dashboard.
2. In a terminal: `scripts/load_test.py queue --env dev --users 6000 --per-user 10`.
3. Wait 2 to 3 minutes (Monitoring is late) and show the instances of `draw-pixel` rising, the backlog then emptying, the
   Firestore requests, and no 5xx.
4. `scripts/load_test.py cleanup --env dev`.

The CI runners scale too (nodes added when jobs queue): see [scaling-demo.md](scaling-demo.md).

## 8. Known limits and what is not proven

- **The six alert policies have never fired.** Only the budget alert was seen end to end (section 6).
- **Only three functions are traced.** The gateway span is not linked to ours.
- **The dashboard lacks the OpenTelemetry metrics**, and `discord.commands` records nothing.
- **A small share of metric exports fail** (about two timeouts in 30 minutes under load); traces did not report any failure.
- **The ceiling of the write path is not found**, and the full web path under load (real Discord tokens) is not tested.
- **A pixel dropped by the rate limit is not reported to the client** (the `202` has already been sent).
- **`create-snapshot`** was measured on about 26 000 pixels; beyond that is extrapolation.
- **The front's slow navigation is not fixed** (below).
- **`GET /pixel` is slow under load** (p95 1.4 s) and not explained.

### The front's slow navigation

Measured: the front loads a chunk by reading its Firestore documents, in pages of 5 000. The chunk `9_9` holds more than
8 000 pixels: **1.06 s and 3.3 MB per page**, about 8 200 reads per load (the free quota is 50 000 reads per day). It also
sends one pixel per request, 8 at a time at most. The planned fix (issue #59), **not done**, is to serve the tiles that
already sit in the bucket through signed links and to listen to Firestore only for the pixels changed since the last
snapshot.

## 9. Source files

| Topic | Files |
| --- | --- |
| Logs (format, trace fields) | [`proxy/logger.go`](../app/functions/proxy/logger.go), [`draw_pixel/logger.go`](../app/functions/draw_pixel/logger.go) |
| OpenTelemetry setup (exporter, resource, sampling) | [`proxy/otel.go`](../app/functions/proxy/otel.go), [`draw_pixel/otel.go`](../app/functions/draw_pixel/otel.go) |
| Custom metrics | [`proxy/metrics.go`](../app/functions/proxy/metrics.go), [`draw_pixel/metrics.go`](../app/functions/draw_pixel/metrics.go) |
| Spans and trace context in the message | [`proxy/publisher.go`](../app/functions/proxy/publisher.go) (`startPublishSpan`), [`draw_pixel/function.go`](../app/functions/draw_pixel/function.go), [`draw_pixel/store.go`](../app/functions/draw_pixel/store.go) |
| Arrival delay of a Discord command | [`proxy/discord.go`](../app/functions/proxy/discord.go) (`interactionAge`) |
| Telemetry rights and settings of each function | [`infra/serverless/modules/function/main.tf`](../infra/serverless/modules/function/main.tf), [`infra/serverless/apis.tf`](../infra/serverless/apis.tf) |
| The warm-up probe | [`infra/serverless/warmer.tf`](../infra/serverless/warmer.tf), [`proxy/discord.go`](../app/functions/proxy/discord.go) |
| Log metrics | [`infra/observability/metrics.tf`](../infra/observability/metrics.tf) |
| The dashboard | [`infra/observability/dashboard.tf`](../infra/observability/dashboard.tf), [`dashboards/overview.json`](../infra/observability/dashboards/overview.json) |
| The alerts and the e-mail channel | [`infra/observability/alerts.tf`](../infra/observability/alerts.tf), [`notifications.tf`](../infra/observability/notifications.tf) |
| The budget alert | [`infra/observability/budget.tf`](../infra/observability/budget.tf), [`dev.tfvars`](../infra/observability/dev.tfvars), [`prd.tfvars`](../infra/observability/prd.tfvars) |
| Load test and replay | [`scripts/load_test.py`](../scripts/load_test.py), [`scripts/replay_dlq.py`](../scripts/replay_dlq.py), [`scripts/test_replay_dlq.py`](../scripts/test_replay_dlq.py) |
| Tests of the instrumentation | [`draw_pixel/otel_test.go`](../app/functions/draw_pixel/otel_test.go), [`proxy/otel_test.go`](../app/functions/proxy/otel_test.go) |

## 10. Related documents

- [Architecture](architecture.md): the path of a pixel and the components.
- [Deployment](deployment.md): enabling trace storage and the first deployment of the `observability` stack.
- [Operations](operations.md): what to do when an alert fires.

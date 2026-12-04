# Operations

A runbook: how to check that the system is healthy, and what to do when something breaks. It is organised by what you see
(an alert, a Discord message, an error code). The tools used to look (logs, traces, dashboard) are described in
[observability.md](observability.md).

Notation: `<project>` is `servtkt-cloudnative-dev` or `servtkt-cloudnative-prd`, the region is `europe-west1`, and `$GW` is
the gateway address of the environment (see the [README](README.md#environments)).

**Read-only versus writing.** Looking is always safe, on `dev` and on `prd`. An action that writes (replaying messages,
rebuilding the tiles, releasing a lock, an `/admin` command) changes the state of the environment: on `prd`, do it
deliberately and, for the commands of the team's tools, with their explicit `prd` flag. The infrastructure itself changes
only through a release (see [deployment.md](deployment.md)).

## 1. Health check

Use it before a demonstration, and after a deployment. Everything is read-only.

`scripts/smoke_test.py --env <env>` runs most of these checks for you in about a minute (it writes nothing, so it is safe on `prd`).
It also runs at the end of every release and full `dev` deployment, and from Actions → **Smoke test** (choose the environment).
On macOS with the python.org Python, a `CERTIFICATE_VERIFY_FAILED` on every HTTP check comes from Python's missing root
certificates, not from the environment: run `Install Certificates.command` from the Python folder in Applications once.

| Check | Command | Healthy |
| --- | --- | --- |
| Every service is ready | `gcloud run services list --region europe-west1 --project <project>` | 8 services, all `True` (`admin-cmd`, `create-snapshot`, `discord-proxy`, `draw-pixel`, `front`, `get-pixel`, `proxy`, `render-grid`) |
| The gateway is awake | `curl -s $GW/discord` | `{"status":"ok"}` |
| The API key is required | `curl -s -o /dev/null -w "%{http_code}\n" "$GW/pixel?x=1&y=1"` | `401` |
| The front answers | `curl -s -o /dev/null -w "%{http_code}\n" https://<front>/` | `200` |
| The two Scheduler jobs run | `gcloud scheduler jobs list --location europe-west1 --project <project>` | `snapshot-every-5-minutes` and `gateway-warmer` enabled |
| The snapshot job runs | `gcloud scheduler jobs describe snapshot-every-5-minutes --location europe-west1 --project <project> --format="value(lastAttemptTime,status.code)"` | last attempt less than 10 minutes ago, no status code. (`generated_at` in `last_snapshot.json` only moves when a pixel changed: an idle environment legitimately has an old one.) |
| Nothing is stuck in a dead-letter queue | the dashboard, or section 3.2 | the three `*-dlq-hold` subscriptions are empty |
| No alert is open | Cloud Monitoring, Alerting | none |
| No drift between the code and the cloud | `cd infra/serverless && terraform plan -var-file=<env>.tfvars -lock=false` | `No changes` (the warm-up job may show a harmless `retry_count`) |

## 2. Where to look first

| Symptom | Go to |
| --- | --- |
| An alert e-mail | [3.1](#31-pixel-queue-late) to [3.6](#36-snapshot-failures-or-old-images), by alert name |
| Discord says "The application did not respond" | [3.7](#37-discord-the-application-did-not-respond) |
| A Discord command is missing, or the endpoint is refused | [3.8](#38-discord-command-missing-or-endpoint-refused) |
| The site or the API answers with an error | [3.9](#39-drawing-fails-or-a-pixel-does-not-appear) |
| A person needs to be blocked, unblocked, or the canvas reset | [3.10](#310-admin-actions) |
| A deployment failed | [3.11](#311-a-deployment-fails) |

## 3. Runbook

### 3.1 Pixel queue late

*The oldest message in `pixel-events` waits more than 2 minutes.* Pixels pile up faster than `draw-pixel` writes them. No
message is lost: they wait, and go to the dead-letter queue only after 10 failures.

1. On the dashboard, look at the instances of `draw-pixel` (it should be rising) and at the 5xx.
2. Look at the Firestore panel: many `ABORTED` responses mean contention. A single very active user with a limit below
   20 000 per minute makes every write fight for the same counter. Raising that user's limit (3.10) removes the counter.
3. If `draw-pixel` stays at few instances, check the logs of the service for errors (query in section 4).

A queue that empties by itself within minutes after a burst is normal.

### 3.2 Messages in a dead-letter queue

*A message used up its attempts (10 for pixels, 5 for the others).* It waits in a `*-dlq-hold` subscription for 7 days.

1. **Count and read** the messages (they return to the queue after the acknowledgement delay, so nothing is removed):
   ```bash
   gcloud pubsub subscriptions pull pixel-events-dlq-hold --project <project> --limit 5
   ```
   The subscriptions are `pixel-events-dlq-hold`, `discord-command-dlq-hold` and `snapshot-dlq-hold`.
2. **Find the cause** in the logs with the `message_id` or the `correlation_id` of the message.
3. **Decide**:
   - an **invalid event** (outside the grid, unknown colour) can never succeed: replaying it is useless. Acknowledge it
     (read it with `--auto-ack`) once you have understood where it came from.
   - a **failure of a dependency** (Firestore unavailable, a bug since fixed): replay it.
4. **Replay** with the tool, which republishes **before** acknowledging (an interruption loses nothing, at worst a
   message is replayed twice, which the workers accept):
   ```bash
   scripts/replay_dlq.py --queue pixel --env dev --dry-run     # look first
   scripts/replay_dlq.py --queue pixel --env dev               # replay, after a confirmation
   scripts/replay_dlq.py --queue snapshot --env dev --max 500 --yes
   ```
   A replayed pixel keeps its **original publication time**, so it can never overwrite a pixel drawn since. The tool
   refuses `prd` unless `--i-know-this-is-prd` is given.
5. **`discord-command` messages are never replayed**: a Discord interaction token lasts 15 minutes (the answer could not be
   delivered), and replaying an admin command would act a second time. Read them by hand.

### 3.3 High 5xx rate

*A service answers 5xx for 5 minutes.*

1. Find the service on the dashboard (5xx per service), then its errors in the logs (query in section 4).
2. Take the `correlation_id` of one error and follow the request through every function.
3. Usual causes: Firestore or Discord unreachable (`503` from `proxy`), a bad deployment (compare with the time of the last
   revision: `gcloud run revisions list --service <name> --region europe-west1 --project <project>`), or a quota.
4. A faulty revision is fixed by a new release (there is no automatic rollback, see [deployment.md](deployment.md#5-releasing-to-prd)).

### 3.4 High proxy latency

*The 95th percentile of `proxy` or `discord-proxy` is above 1.5 s* (Discord gives up at 3 s).

1. On the dashboard, look at the instances and the container CPU of the two proxies. Each keeps one warm instance and
   handles 40 concurrent requests: a burst beyond that needs new instances, and a new instance takes a moment to start.
2. Look at the trace of a slow request (Trace Explorer, filter on the service) to see where the time goes: Discord
   (`GET /users/@me`), the publication, or the instance start.
3. If the slowness is **before** the proxy, see 3.7.

### 3.5 Cluster nodes saturated

*The CPU of the GKE nodes is above 85 % for 10 minutes.* This concerns the **CI runners**, not the application. The runner
pool grows up to a ceiling (a cost guard): if jobs pile up, they wait for a node. Nothing to fix unless jobs are late; see
[scaling-demo.md](scaling-demo.md).

### 3.6 Snapshot failures, or old images

*A pass of `create-snapshot` failed, or `/get` shows an old image.* Pub/Sub retries a failed pass up to 5 times, and `/get`
keeps showing the last successful snapshot.

1. Read the error in the logs of `create-snapshot`.
2. Check how old the images are: `gcloud storage cat gs://<project>-snapshots/meta/last_snapshot.json` (`generated_at`). It only moves when a pixel changed since the previous pass, so an old date is normal if nobody has drawn.
3. Run a pass by hand. The Scheduler publishes an empty message; a **full rebuild** from Firestore (after damaged images or
   a change of palette) is asked with:
   ```bash
   gcloud pubsub topics publish snapshot --project <project> --message='{"full": true}'
   ```
4. Only one instance of `create-snapshot` runs at a time, so a long full rebuild delays the next passes.

Remember that the tiles are **a copy**: losing them loses nothing, they are rebuilt from Firestore.

### 3.7 Discord: "The application did not respond"

Discord gives **3 seconds** to answer. The proxy itself answers in about 0.1 s, so look at where the time went.

1. Find the command in the logs of `discord-proxy` around that time (`jsonPayload.message="interaction reçue"`) and read
   `arrival_delay_ms`, the time between Discord creating the interaction and the request reaching the proxy.
   - **High (over about 2 s)**: the delay is before our code. The usual cause is a **gateway that went to sleep** (about 3 s
     to wake up). Check that the warm-up job is running (`gcloud scheduler jobs describe gateway-warmer --location europe-west1 --project <project>`,
     last attempt less than 5 minutes ago) and trigger it (`gcloud scheduler jobs run gateway-warmer --location europe-west1 --project <project>`).
   - **Low**: the time is inside the proxy; open its trace and the latency panel of the dashboard (3.4).
2. **No log at all**: the request never reached the proxy. Check the gateway logs
   (`resource.type="apigateway.googleapis.com/Gateway"`) and the Interactions Endpoint URL (3.8).
3. For `/get`, `/snapshot` and `/admin` the message stays on "thinking…" if the worker fails: look at the logs of
   `render-grid` or `admin-cmd`. A worker that fails 5 times tells the user that the command may not have been applied.

### 3.8 Discord: command missing, or endpoint refused

| Symptom | Cause and fix |
| --- | --- |
| The portal refuses to save the **Interactions Endpoint URL** | Discord sends a signed ping and expects a signed answer: the public key in `<env>.tfvars` (`discord_public_key`) must be the one of **this** Discord application, and the release that carries it must be deployed. The URL is the gateway address followed by `/discord`. |
| Every command answers `401` in the logs (`signature invalide`) | the public key does not match the application: fix the variable and deploy |
| A command does not appear in Discord | it was not registered, or a later registration replaced the list. Run `scripts/register_discord_commands.sh` (the bot token is typed in, hidden). **Global** commands take up to an hour to appear; with `GUILD_ID` they are immediate on one server, which is useful for tests. |
| `403` when registering | the application must be installed on the server with the `applications.commands` scope |
| `/draw` offers an old list of colours | the colours come from `config/palette.json` at registration time: register again |

An application has **one** interaction URL, shared by `dev` and `prd`: whichever environment the URL points to is the one
that receives the commands.

### 3.9 Drawing fails, or a pixel does not appear

**By answer code** (`POST /draw`, see [api.md](api.md#3-post-draw)):

| Code | Meaning | What to do |
| --- | --- | --- |
| `401` (gateway) | no API key, or a wrong one | check the key the front was built with: it is the key of **that** environment |
| `401` `authentification requise` / `jeton invalide` | no Discord token, or an expired one | sign in again in the front |
| `403` on the pre-flight | the origin is not allowed | the front's address must be in `cors_allowed_origins` of the environment |
| `423` `dessin en pause` | an administrator paused drawing | `/admin resume` |
| `503` | Discord, Firestore or the queue could not be reached | read the logs of `proxy`; try again |

**Accepted (`202`) but the pixel never appears.** The write is asynchronous: look for it in this order.

1. **Dropped by the rate limit**: logs with `jsonPayload.message="pixel abandonné : limite de débit"` for that user. Raise the
   limit (3.10). The front reads the user's `ratelimits` document to show the wait.
2. **Older than the last clear**: a pixel published before an `/admin clear` is ignored.
3. **In a dead-letter queue**: see 3.2.
4. **Still queued**: see 3.1.
5. **Overwritten**: someone drew on the same pixel after; the most recent message wins.

**A pixel shows in the front but not in `/get`**: the images are rebuilt every 5 minutes (3.6).

### 3.10 Admin actions

All of these are Discord commands (see [api.md](api.md#admin)), run by someone who holds an administrator role.

| Need | Command |
| --- | --- |
| Stop everyone from drawing | `/admin pause`, then `/admin resume` |
| Reset the canvas | `/admin clear` (a snapshot is triggered at once) |
| Limit, or block, one person | `/admin ratelimit limit:0 user:@someone` (`0` blocks) |
| Limit everybody | `/admin ratelimit limit:60` |
| Remove every limit | `/admin ratelimit limit:20000` (20 000 or more is "unlimited") |

A change takes effect within about 10 seconds. If nobody can use `/admin`, the role identifier in `admin_role_ids` does not
match a role that the person holds on the Discord server (3.8 for the registration, [security.md](security.md) for the roles).

### 3.11 A deployment fails

| Symptom | Cause and fix |
| --- | --- |
| `404 Cannot find metric … up to 10 minutes` on an alert policy | a new log metric is not yet known to Cloud Monitoring. Wait about 10 minutes and re-run the failed job. |
| `403` from a Terraform job | the deployer lacks a role: apply the stack `access` of that environment by hand, then re-run. |
| `Error acquiring the state lock` | another run is using the state, or one was interrupted. Wait for the run. If none is running, release the lock with the identifier shown (`terraform force-unlock <id>`). Never when a run is in progress. |
| The plan differs from what you read | a saved plan goes stale: plan again before applying. |
| A release run waits forever | the release waits for its approval: open the run and review the deployment. |
| A test or plan job stays queued ("Waiting for a runner") | the runners cluster of that environment is suspended: resume it (section 3.13). |
| The `runners` step of a release fails on a timeout | the runners cluster is suspended and the Helm release waits for pods that cannot start: resume it, then re-run. |
| A tag was pushed on the wrong commit | cancel the run **before approving** (`gh run cancel <id>`): see [deployment.md](deployment.md#5-releasing-to-prd). |

### 3.12 After a load test

`scripts/load_test.py cleanup --env dev` removes the test pixels (the `load-*` users), their counters, and the test
messages left in the dead-letter queue. It does not clear the image `tiles/19_19.png` of the bucket, which holds the test
pixels until the next snapshot rewrites it (or until you delete the object). The script refuses `prd`.

### 3.13 Suspend or resume the runners cluster

When nobody works on the project, the cluster of the self-hosted runners can be turned off to save money: **Actions →
Runners cluster → Run workflow**, choose the environment and `suspend`, `resume` or `status` (`prd` waits for an
approval).

- **Suspend** sets the system pool to 0 nodes. The runners pool is already at 0 when idle, so no node is left; the
  cluster itself stays (its control plane is covered by the GKE free tier), with its configuration and the Helm releases.
- **Resume** sets the system pool back to 1 node and waits until the controller and one listener per scale set are
  ready (a few minutes).
- **While suspended**, a job aimed at our runners stays queued on GitHub and starts after the resume: nothing to change
  in the `RUNNER_*` variables. To run jobs anyway, empty those variables: the jobs fall back to `ubuntu-latest`.
- Resume **before a release** that changes the `runners` stack: its Helm release waits for pods that cannot start.
- Terraform sets the node count only when the pool is created (`ignore_changes` in `infra/foundation/gke.tf`), so a
  release leaves the cluster as it is, suspended or not.

```bash
gh workflow run runners-cluster.yml -f env=dev -f action=suspend   # the same from the command line
```

## 4. Useful queries

```text
# every error, in every function
resource.type="cloud_run_revision" severity>=ERROR

# one function
resource.labels.service_name="draw-pixel" severity>=WARNING

# one request, through every function
jsonPayload.correlation_id="<id>"

# Discord commands with their arrival delay
jsonPayload.message="interaction reçue"

# the gateway itself
resource.type="apigateway.googleapis.com/Gateway"
```

Run them in Logs Explorer, or with `gcloud logging read '<query>' --project <project> --limit 20`.

## 5. What cannot be recovered

Be aware of these before a demonstration:

- **Firestore has no backup or export configured.** The pixels exist only there. Deleting the documents, or a bad manual
  edit, cannot be undone from this repository.
- **`/admin clear` does not delete the documents**: it records a date and readers ignore older pixels. In principle the
  pixels could be shown again by removing `cleared_at` from `config/state` by hand, but this is not a supported procedure
  and was never tested.
- **The tiles are a copy**: they can always be rebuilt from Firestore (3.6). Replaced versions are kept 7 days.
- **Failed messages** are kept 7 days in the dead-letter subscriptions.
- **The Terraform state** is versioned in its bucket, so an earlier state can be recovered.
- **The bot token** exists nowhere: if it is lost, generate a new one in the Discord portal and register the commands again.

## 6. Source files

| Topic | Files |
| --- | --- |
| Replaying failed messages | [`scripts/replay_dlq.py`](../scripts/replay_dlq.py), [`scripts/test_replay_dlq.py`](../scripts/test_replay_dlq.py) |
| The dead-letter queues and their subscriptions | [`infra/serverless/messaging.tf`](../infra/serverless/messaging.tf), [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf) |
| The alerts and what they tell you to do | [`infra/observability/alerts.tf`](../infra/observability/alerts.tf) |
| Rebuilding the tiles (`{"full": true}`) | [`create_snapshot/function.go`](../app/functions/create_snapshot/function.go), [`create_snapshot/snapshot.go`](../app/functions/create_snapshot/snapshot.go) |
| The warm-up job | [`infra/serverless/warmer.tf`](../infra/serverless/warmer.tf) |
| The arrival delay of a command | [`proxy/discord.go`](../app/functions/proxy/discord.go) (`interactionAge`) |
| Registering the Discord commands | [`scripts/register_discord_commands.sh`](../scripts/register_discord_commands.sh) |
| `/admin`: pause, clear, limits | [`admin_cmd/function.go`](../app/functions/admin_cmd/function.go), [`admin_cmd/store.go`](../app/functions/admin_cmd/store.go) |
| Rate limit | [`draw_pixel/ratelimit.go`](../app/functions/draw_pixel/ratelimit.go), [`draw_pixel/limits.go`](../app/functions/draw_pixel/limits.go) |
| Load test and its clean-up | [`scripts/load_test.py`](../scripts/load_test.py) |
| Deployment and its pitfalls | [`.github/workflows/terraform-deploy.yml`](../.github/workflows/terraform-deploy.yml), [`deployment.md`](deployment.md) |

## 7. Related documents

- [Observability](observability.md): the tools used above.
- [API and Discord commands](api.md): the codes and commands mentioned.
- [Deployment](deployment.md): releases, manual steps and known issues.
- [Security](security.md): who may do what.

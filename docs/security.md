# Security

Who can do what, how each caller is identified, where the secrets are, and what the project knowingly accepts. The
mechanisms of the API are described in [api.md](api.md); the components in the [architecture](architecture.md).

## 1. What is protected, and from whom

| Asset | Threat | Main protection |
| --- | --- | --- |
| The canvas (its integrity) | someone draws without being allowed, floods the grid, or edits it directly | every write goes through the gateway, the queue and `draw-pixel`; the browser cannot write to Firestore; Discord token, per-user rate limit, `/admin pause` |
| The administrative commands | a regular user tries `/admin` | a Discord role listed in `admin_role_ids`, checked from the signed request |
| The Google Cloud project | a leaked key, or a function that can do too much | no long-lived key anywhere; one service account per function with only what it needs |
| The deployments | an untrusted change reaches `prd` | pull request, signed commits, a signed tag on `main`, and a manual approval of each release |
| Secrets | a secret ends up in the repository or in a log | the only application secret, the Discord public key, is public by nature; the bot token is never stored |

## 2. How each caller is identified

| Caller | Identified by | Checked in |
| --- | --- | --- |
| A browser (`POST /draw`, `GET /pixel`) | the API key, and for drawing the user's **Discord access token** | the gateway (key), `proxy` (token, through `GET /users/@me`) |
| Discord (`POST /discord`) | Discord's **Ed25519 signature** over the timestamp and the body, with the application's public key, and a timestamp **within 5 minutes** of the function's clock | `discord-proxy` |
| The gateway, calling a function | an **OIDC token** of its own service account `gateway-sa` | Cloud Run (invoker role) |
| Pub/Sub, calling a worker | an **OIDC token** of `pubsub-push-sa` | Cloud Run (invoker role) |
| A function, calling Firestore, Pub/Sub or the bucket | its own **service account** (no key file: the platform provides the identity) | Google IAM |
| GitHub Actions | **OIDC** (Workload Identity Federation), only for jobs bound to an allowed GitHub environment | Google Cloud |
| A person using `/admin` | the **roles** in the signed Discord request | `admin-cmd` |

Details worth knowing:

- The Discord token proves **who is drawing**: the identifier Discord returns becomes the author of the pixel. The token
  is never written to the logs. The identity cache is keyed by a SHA-256 hash of the token, so the token itself is not
  kept in memory. A Discord outage is never cached as "invalid".
- The roles used by `/admin` come from the signed request, so a user cannot claim a role. In a private message Discord
  sends no roles, so nobody is an administrator there. Without any configured role, nobody is.
- The functions are Cloud Run services whose **invoker permission** is restricted (section 3.2): calling one directly
  without the right identity token answers `403`, so the gateway and Pub/Sub are the only ways in.

## 3. Least privilege

### 3.1 One service account per function

Each function runs as its own service account (created in the shared module). Every account may write logs and send
telemetry (`roles/logging.logWriter`, `roles/telemetry.writer`, `roles/serviceusage.serviceUsageConsumer`); on top of that:

| Function | Firestore | Pub/Sub | Bucket | Other |
| --- | --- | --- | --- | --- |
| `proxy` | read (`datastore.viewer`) | publish on `pixel-events` | none | none |
| `discord-proxy` | read (`datastore.viewer`) | publish on `pixel-events` and `discord-command` | none | read the secret `discord-public-key` |
| `get-pixel` | read (`datastore.viewer`) | none | none | none |
| `draw-pixel` | read and write (`datastore.user`) | none | none | none |
| `admin-cmd` | read and write (`datastore.user`) | publish on `snapshot` | none | none |
| `create-snapshot` | read (`datastore.viewer`) | none | object administrator on the snapshot bucket | none |
| `render-grid` | none | none | object administrator on the snapshot bucket | token creator on **itself** (to sign links) |

Consequences: only `draw-pixel` and `admin-cmd` can write Firestore; `render-grid` cannot read the database at all; the
proxies can only publish, never consume; only `admin-cmd` can publish on `snapshot` (besides the Scheduler).

### 3.2 Who may call what

| Callee | May be invoked by |
| --- | --- |
| `proxy`, `discord-proxy`, `get-pixel` | `gateway-sa` only |
| `draw-pixel`, `admin-cmd`, `create-snapshot`, `render-grid` | `pubsub-push-sa` only (through their push subscriptions) |
| `front` (the web app) | everybody (`allUsers`): it is a public web site |

The Pub/Sub service agent may create tokens for `pubsub-push-sa` (so that it can sign the push calls). It also publishes
to the dead-letter topics and acknowledges on the subscriptions it needs.

### 3.3 Data access

- **Firestore security rules** (for browsers): `pixels` readable, never writable; `config/state`, `ratelimits/{user}`
  and `users/{user}` readable one document at a time; everything else closed. Functions are not subject to the rules and
  are limited by the roles above. See [storage.md](storage.md#16-security-rules).
- **Snapshot bucket**: public access prevented, uniform bucket-level access, only the two service accounts above. Discord
  gets a **signed link valid one hour**, signed through the IAM API with the function's own identity (no private key).
- **Secret Manager**: one secret, readable only by `discord-proxy`.

### 3.4 The deployer and the humans

The `github-deployer` account is what the pipelines act as. Its roles are listed in [`infra/access/main.tf`](../infra/access/main.tf):

| Area | Roles |
| --- | --- |
| Terraform state | object administrator on the state bucket |
| Network, cluster | network administrator, Kubernetes Engine administrator, service account user |
| The application | administrator of Cloud Run, Cloud Functions, API Gateway, API keys, Firebase rules, Storage, Artifact Registry, Cloud Scheduler, Pub/Sub and Secret Manager; Datastore owner; service usage administrator; service account administrator; project IAM administrator **limited to the functions' runtime roles** |
| Observability | monitoring editor, logging configuration writer |
| Read | viewer, security reviewer |

- Only this repository can use it: the Workload Identity provider has the condition
  `assertion.repository == "<organisation>/<repository>"`, so a token from any other repository is refused.
- **`roles/resourcemanager.projectIamAdmin` is conditional**: Terraform creates the project-level bindings of the
  functions' identities, so the deployer may edit the project IAM policy, but an IAM condition
  (`modifiedGrantsByRole.hasOnly`) limits it to their runtime roles: `datastore.user`, `datastore.viewer`,
  `logging.logWriter`, `telemetry.writer`, `serviceusage.serviceUsageConsumer`. It can no longer grant itself (or anyone)
  Owner, Editor or an administrator role. A function that needs another project-level role means adding it to
  `deployer_grantable_roles` in `infra/access/main.tf` and applying `access` by hand first.
- **The functions are built by `function-builder`** (`roles/cloudbuild.builds.builder` only), not by the default Compute
  service account, and the default Compute and App Engine accounts no longer hold Editor (removed by `access`,
  `build.tf`). Nothing runs as them: every function, the front, the gateway and the GKE nodes have their own identity.
  The deployer can still act as any service account of the project (service account user), but none of them has more
  rights than it.
- The stack `access`, which holds these rights, is **applied by hand**, never by the pipeline.
- The team's administrator account also holds Pub/Sub administrator, Secret Manager administrator and Datastore owner
  (for tests and debugging).

## 4. Secrets and credentials

| Item | Where it is | Who can read it | Notes |
| --- | --- | --- | --- |
| Discord **public key** | Secret Manager `discord-public-key`, written by Terraform from the variable | `discord-proxy` | public by nature (it only verifies signatures) |
| Discord **bot token** | **nowhere** | nobody | typed (hidden) into `scripts/register_discord_commands.sh` to register the commands, passed to `curl` on its standard input, never shown or stored |
| Discord **user access token** | in each request | `proxy` | checked then discarded; only its hash is cached; never logged |
| **API key** | built into the front's JavaScript | **anybody** who opens the page | restricted to this API only; it is not a secret (section 6) |
| Cloud credentials in GitHub | **none** | | OIDC only |
| Function identities | provided by the platform | the function | no key file exists |
| **GitHub App private key** (self-hosted runners) | Secret Manager, read by the `runners` stack into a Kubernetes secret | the runner controller | its value therefore also sits in that stack's Terraform state |
| **Terraform state** | bucket `<project>-tfstate-eu` | the deployer and the team | created private, versioned and with public access prevented by `bootstrap_env.sh` |

Nothing secret is in the repository. The `.tfvars` files hold only values that are not secret: project identifiers, allowed
origins, the Discord public key, the administrator role identifier, and the name of the team's administrator account.

## 5. Pipeline and repository

- **Signed commits** and **signed release tags** (GPG), so the author of a change is known.
- **Pull requests only** into `dev`; `main` moves only through a release pull request ([dev-conventions.md](dev-conventions.md)).
- Every pull request runs a Terraform **plan** (`prd` plans for a release pull request, which must pass).
- A release deploys only if the tagged commit **is on `main`**, and it waits for the **approval of the `prd` reviewers**
  (one approval covers all the stacks of the release).
- **No cloud key**: the pipelines authenticate with OIDC. The deployer account can be used only by jobs of this repository
  bound to an allowed GitHub environment (`dev`; `prd` and `prd-plan`, see `github_environments` in
  [`infra/access`](../infra/access)): a workflow without an environment, or a token from another repository, is refused.
- The release flow, step by step, is in [deployment.md](deployment.md#5-releasing-to-prd).

## 6. Abuse controls

| Control | What it stops |
| --- | --- |
| API key on `/draw` and `/pixel` | random traffic that does not know it (not a real barrier: the key is public) |
| Discord token on `/draw` | anonymous drawing; ties every pixel to a Discord account |
| **Per-user rate limit** (default 20 000 per minute, changeable with `/admin ratelimit`) | one account flooding the grid; `0` blocks an account |
| `/admin pause` and `/admin clear` | an emergency stop and a reset |
| Input validation (grid 0 to 9999, palette numbers) in the proxies **and again** in the worker | a malformed or hostile message, even from our own proxies |
| Request body limited to 1 MiB on `/discord` | oversized requests |
| Signature timestamp within 5 minutes | a captured valid Discord request being replayed later |
| `max_instances = 50` on `proxy`, `discord-proxy` and `draw-pixel` | a spike or abuse driving cost and Firestore load without limit (33 instances were enough for 2 800 pixels/s) |
| CORS with an explicit list of origins (no wildcard) | other web sites calling the API from a browser |
| Dead-letter queues | a poisoned message blocking the others |

## 7. Known limits and accepted risks

These are not hidden: they are decisions or open points.

- **The API key is public.** The front must send it, so it is readable in the browser. It is restricted to this API but
  it is not a credential. What really identifies and limits a person is the Discord token and the rate limit. This is a
  question worth asking the course staff.
- **Anybody can read the pixels** (and the Discord identifier of their authors), by design: the canvas is public.
- **A replay inside the 5-minute window is still accepted.** The signature check refuses a timestamp more than 5 minutes
  from the function's clock, which is the usual compromise; a captured request can be sent again within that window.
- **The deployer can still grant the functions' runtime roles to any member** (section 3.4): harmless roles, but a
  compromised pipeline could, for instance, give Firestore access to an outside account. The review and the approval
  before `prd` remain the protection.
- **The runners' GitHub App key is in the `runners` state** (section 4). The state bucket must stay private.
- **One Discord application for both environments**, with one interaction URL and one set of `admin_role_ids`: a Discord
  administrator of that server is an administrator of both `dev` and `prd`.
- **The budget alert only warns** ([observability.md](observability.md#budget-alert)): it stops nothing. To create it, the
  deployer holds `roles/billing.costsManager` on the shared billing account. Cost control relies on scale limits (`max_instances`) and on keeping only one always-on instance for each of three functions
  (`proxy`, `discord-proxy`, `draw-pixel`).
- **Logs contain user identifiers and coordinates** (they are the same data as the public canvas), and are kept by Cloud
  Logging with its default retention.

## 8. Source files

| Topic | Files |
| --- | --- |
| The function accounts and their common roles | [`infra/serverless/modules/function/main.tf`](../infra/serverless/modules/function/main.tf) |
| Per-function permissions, invokers, the gateway account | [`infra/serverless/main.tf`](../infra/serverless/main.tf), [`workers.tf`](../infra/serverless/workers.tf), [`snapshots.tf`](../infra/serverless/snapshots.tf), [`messaging.tf`](../infra/serverless/messaging.tf) |
| The API key and its restriction | [`infra/serverless/main.tf`](../infra/serverless/main.tf) (`google_apikeys_key.pixel`) |
| The Discord secret | [`infra/serverless/secrets.tf`](../infra/serverless/secrets.tf) |
| Firestore security rules | [`infra/serverless/firestore.tf`](../infra/serverless/firestore.tf) |
| The private bucket and signed links | [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf), [`render_grid/store.go`](../app/functions/render_grid/store.go) |
| OIDC and the deployer's roles | [`infra/access/main.tf`](../infra/access/main.tf) |
| The runners' secret | [`infra/runners/main.tf`](../infra/runners/main.tf) |
| The public front | [`infra/frontend/main.tf`](../infra/frontend/main.tf) |
| Discord signature check | [`proxy/discord.go`](../app/functions/proxy/discord.go) (`verifySignature`), [`proxy/discord_test.go`](../app/functions/proxy/discord_test.go) |
| Discord token check and cache | [`proxy/auth.go`](../app/functions/proxy/auth.go), [`proxy/authcache.go`](../app/functions/proxy/authcache.go) |
| Admin role check | [`admin_cmd/admin.go`](../app/functions/admin_cmd/admin.go) |
| Rate limit | [`draw_pixel/ratelimit.go`](../app/functions/draw_pixel/ratelimit.go), [`draw_pixel/limits.go`](../app/functions/draw_pixel/limits.go) |
| Input validation | [`proxy/function.go`](../app/functions/proxy/function.go), [`draw_pixel/function.go`](../app/functions/draw_pixel/function.go) |
| CORS | [`proxy/cors.go`](../app/functions/proxy/cors.go), [`get_pixel/cors.go`](../app/functions/get_pixel/cors.go) |
| Handling of the bot token | [`scripts/register_discord_commands.sh`](../scripts/register_discord_commands.sh) |
| Signed commits, branches, releases | [`dev-conventions.md`](dev-conventions.md), [`.github/workflows/terraform-deploy.yml`](../.github/workflows/terraform-deploy.yml) |

## 9. Related documents

- [API and Discord commands](api.md): the authentication of each route.
- [Storage](storage.md): what each store holds and its access rules.
- [Deployment](deployment.md): the pipelines and the manual steps.

# Documentation

Internal documentation of the pixel canvas: a serverless, event-driven application on Google Cloud, deployed
as code in two environments (`dev` and `prd`).

New here? Read the [architecture](architecture.md) first: it has the diagram, the list of components, and a table
that maps each feature to its source files.

## Which document answers my question?

| I want to… | Read |
| --- | --- |
| understand how the system is built, and find the code of a feature | [architecture.md](architecture.md) |
| call the API or use the Discord commands | [api.md](api.md) |
| know what is stored in Firestore and in the bucket | [storage.md](storage.md) |
| deploy, release to production, or create a new environment | [deployment.md](deployment.md) |
| know who can do what, and where the secrets are | [security.md](security.md) |
| look at logs, traces, metrics and alerts, or read the load-test results | [observability.md](observability.md) |
| fix a problem (failed messages, a stuck snapshot, an alert) | [operations.md](operations.md) |
| find the command for a task (get information, test, push, deploy, register Discord commands) | [commands.md](commands.md) |
| understand why a choice was made | [decisions.md](decisions.md) |
| contribute: branches, commits, pull requests | [dev-conventions.md](dev-conventions.md) |
| see how the CI runners scale | [scaling-demo.md](scaling-demo.md) |

## Repository map

```text
.
├── app/
│   ├── functions/                  Go Cloud Run functions, one Go module each
│   │   ├── proxy/                    web and Discord entry points (Proxy, DiscordProxy)
│   │   ├── draw_pixel/               worker: writes pixels, applies the rate limit
│   │   ├── admin_cmd/                worker: /admin (pause, resume, clear, ratelimit)
│   │   ├── get_pixel/                GET /pixel
│   │   ├── render_grid/              worker: /get and /snapshot images
│   │   └── create_snapshot/          worker: rebuilds the tiles
│   └── frontend/                   React front, served by nginx in a container
├── config/
│   └── palette.json                colour palette shared by the functions and the front
├── infra/                          one Terraform stack per folder
│   ├── access/                       GitHub OIDC (Workload Identity), the deployer's rights
│   ├── foundation/                   network and GKE cluster
│   ├── runners/                      self-hosted GitHub runners on the cluster
│   ├── serverless/                   gateway, functions, Pub/Sub, Firestore, bucket, secrets, schedulers
│   ├── frontend/                     the Cloud Run service that serves the front
│   └── observability/                log metrics, dashboard, alerts
├── scripts/                        environments, front deployment, Discord commands, load tests, replay
├── docs/                           this documentation
└── .github/workflows/              CI/CD: plans, deployments, tests, front image
```

Every stack has a `<env>.tfvars` file (the values of an environment) and a `backends/<env>.hcl` file (where its state
is stored).

## Environments

| | `dev` | `prd` |
| --- | --- | --- |
| Google Cloud project | `servtkt-cloudnative-dev` | `servtkt-cloudnative-prd` |
| Region | `europe-west1` | `europe-west1` |
| Front | `https://front-1015645511944.europe-west1.run.app` | `https://front-1059498870523.europe-west1.run.app` |
| API gateway | `https://pixel-gw-cykx44js.ew.gateway.dev` | `https://pixel-gw-diq69sl7.ew.gateway.dev` |
| Role | the team's sandbox, applied from any branch | the reference environment: updated only by a release |

The gateway address contains a random identifier: it changes if an environment is destroyed and rebuilt. Read the
current one with `terraform output gateway_url` in `infra/serverless`.

## Keeping the documentation true

The documentation is only useful while it matches the code. When you change one of these, update the matching file in
the same pull request:

| Change | Update |
| --- | --- |
| a function, a topic, a subscription, a Scheduler job, a store | [architecture.md](architecture.md) and the diagram `flow.png` |
| a gateway route, an authentication rule, a Discord command | [api.md](api.md) |
| a Firestore collection or field, a bucket folder | [storage.md](storage.md) |
| a Terraform stack, a pipeline, a manual step | [deployment.md](deployment.md) |
| a service account, a role, a secret, a Firestore rule | [security.md](security.md) |
| a metric, an alert, a dashboard | [observability.md](observability.md) |
| a design choice and its reason | [decisions.md](decisions.md) |

Documents are written in English.

## Glossary

| Term | Meaning |
| --- | --- |
| **Chunk** / **tile** | A block of 500 × 500 pixels (the grid has 20 × 20 of them). Its identifier is `cx_cy`. The front listens to Firestore per chunk, and the snapshot makes one image (a tile) per chunk. |
| **Snapshot** | Two different things. The **`/snapshot` Discord command** returns an image of the grid. The **`snapshot` topic** triggers `create-snapshot`, which rebuilds the tiles every 5 minutes. |
| **Dead-letter queue (DLQ)** | Where Pub/Sub puts a message after too many failed deliveries (10 for pixels, 5 for the others). Messages stay readable for 7 days and can be replayed. |
| **Deferred reply** | Discord requires an answer within 3 seconds. The proxy answers "thinking…" at once, and a worker edits the message later through a webhook. |
| **Warm-up** | The probe that calls the gateway every 5 minutes so that it never goes to sleep (a sleeping gateway takes about 3 seconds to wake up). |
| **Workload Identity (OIDC)** | How GitHub Actions authenticates to Google Cloud without any stored key. |
| **Trace** | The path of one request across the proxy, the queue and the worker, visible in Cloud Trace. |

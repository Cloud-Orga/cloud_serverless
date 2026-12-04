# Pixel canvas

A collaborative pixel canvas (a 10 000 × 10 000 grid, 16 colours), built **serverless and event-driven** on Google Cloud. People
draw from a web app (Discord login) or with Discord slash commands, and everyone sees the same canvas in real time.

| | |
| --- | --- |
| Production (`prd`) | front `https://front-1059498870523.europe-west1.run.app` |
| Sandbox (`dev`) | front `https://front-1015645511944.europe-west1.run.app` |
| Cloud | Google Cloud, `europe-west1`, two projects (`servtkt-cloudnative-dev`, `servtkt-cloudnative-prd`) |
| Stack | Go Cloud Run functions, API Gateway, Pub/Sub, Firestore, Cloud Storage, Terraform, GitHub Actions |

## How it works

```text
browser / Discord ──► API Gateway ──► proxy ──► Pub/Sub ──► worker ──► Firestore ──► the front (real time)
                                         └─ answers at once        └─ a bucket of tiles feeds /get and /snapshot
```

A drawing is **accepted, queued, then written**: the proxy checks the request and answers immediately, and a worker writes the pixel from
the queue. The front listens to Firestore and shows the result. Discord commands (`/draw`, `/get`, `/snapshot`, `/admin`) take the same
path; the slow ones answer "thinking…" and a worker edits the message when the work is done.

The diagram and the components are in [docs/architecture.md](docs/architecture.md).

## Documentation

Start with [docs/README.md](docs/README.md), which says which document answers which question.

| Document | Content |
| --- | --- |
| [Architecture](docs/architecture.md) | the diagram, the components, the flows, and where the code is |
| [API and Discord commands](docs/api.md) | routes, authentication, errors, commands |
| [Storage](docs/storage.md) | Firestore, the bucket, formats, access |
| [Deployment](docs/deployment.md) | the Terraform stacks, the pipelines, releases, manual steps |
| [Security](docs/security.md) | who can do what, secrets, accepted risks |
| [Observability](docs/observability.md) | logs, traces, metrics, alerts, load-test results |
| [Operations](docs/operations.md) | health check and what to do when something breaks |
| [Commands](docs/commands.md) | the main commands: information, tests, Git, deployment, Discord, operations |
| [Design decisions](docs/decisions.md) | why it is built this way |
| [Development conventions](docs/dev-conventions.md) | branches, commits, pull requests, releases |

## Repository

```text
app/functions/   Go functions: proxy, draw_pixel, admin_cmd, get_pixel, render_grid, create_snapshot
app/frontend/    React front, served by nginx on Cloud Run
config/          palette.json, shared by the functions and the front
infra/           one Terraform stack per folder (access, foundation, runners, serverless, frontend, observability)
scripts/         environments, front deployment, Discord commands, load tests, replay tool
docs/            the documentation
.github/         CI/CD pipelines
```

## Working on the code

**Functions** (Go 1.27, one module per function):

```bash
cd app/functions/draw_pixel      # or any other function
go vet ./... && go test -race ./...
```

**Front** (Node, Vite):

```bash
cd app/frontend
cp .env.example .env             # fill in the Discord client id and the gateway key (ask the team)
npm ci
npm run dev                      # http://localhost:3000
npm run lint && npm run typecheck && npm test
```

**Infrastructure**: change a stack under `infra/`, open a pull request into `dev` (it runs a Terraform plan), and test it on `dev` with the
*Terraform Deploy Dev* workflow. `prd` changes only through a release: a signed tag on `main`, with one approval of the `prd` reviewers. The details are
in [docs/deployment.md](docs/deployment.md) and [docs/dev-conventions.md](docs/dev-conventions.md).

## Contributing

Work on a short-lived branch from `dev`, with signed commits and a pull request. The rules are in
[docs/dev-conventions.md](docs/dev-conventions.md).

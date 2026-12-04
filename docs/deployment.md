# Deployment

How the infrastructure and the application reach Google Cloud: the Terraform stacks, the pipelines, how to test on `dev`,
how to release to `prd`, and the steps that are still manual. The branching and release rules are in
[dev-conventions.md](dev-conventions.md); this document describes what the pipelines do.

## 1. Overview

```mermaid
flowchart LR
    B[Branch] -->|pull request| D[dev]
    D -->|"Terraform Deploy Dev (by hand)"| DEV[(dev environment)]
    D -->|"release pull request"| M[main]
    M -->|"signed tag vX.Y.Z"| REL[Terraform Deploy]
    REL -->|"one approval, then one stack at a time"| PRD[(prd environment)]
    REL --> SITE[front image on Cloud Run]
```

- **Everything is code.** Terraform builds the infrastructure (six stacks), the functions are zipped and built from their
  source by Terraform, and the front is a container image built by a script.
- **No cloud key in GitHub.** The pipelines authenticate to Google Cloud with OIDC (Workload Identity Federation) and
  act as the `github-deployer` service account.
- **`dev` is a sandbox, `prd` is the reference.** `dev` is deployed by hand, from any branch, to test work through the
  pipeline. `prd` changes only through a release: a signed tag on `main`, then one approval for the whole release.

## 2. The stacks

One folder per stack under `infra/`, one state per stack and environment. They are applied in this order:

| # | Stack | Holds | Applied by |
| --- | --- | --- | --- |
| 0 | `access` | GitHub OIDC pool and provider, the `github-deployer` service account and its roles | **by hand** (it holds the deployer's own rights) |
| 1 | `foundation` | VPC, subnet, router and NAT, the GKE cluster and its node pools, the registry of the runner images | the pipelines |
| 2 | `runners` | the GitHub Actions Runner Controller and the two runner scale sets (Helm); its job first builds the Go runner image if its Dockerfile changed (`scripts/build_runner_image.sh`) | the pipelines |
| 3 | `serverless` | gateway, functions, Pub/Sub, Firestore, bucket, secret, Scheduler jobs | the pipelines |
| 4 | `frontend` | Artifact Registry, the front's service account, the Cloud Run service `front` | the pipelines |
| 5 | `observability` | log metrics, dashboard, alert policies, e-mail channel | the pipelines |
| 6 | the site | builds the front image and deploys it to the `front` service | the pipelines (`scripts/deploy_site.sh`) |

- Each stack has `<env>.tfvars` (the values of an environment) and `backends/<env>.hcl` (where its state is stored: the
  bucket `<project>-tfstate-eu`, created before the stacks).
- A stack that needs another one reads what it needs from the cloud (for instance the front is built with the gateway
  address read from the `serverless` outputs), so the order above matters on a fresh environment.

## 3. The pipelines

All workflows are in [`.github/workflows/`](../.github/workflows). They authenticate with the GitHub environment
variables `WIF_PROVIDER` and `DEPLOYER_SA`.

| Workflow | Trigger | What it does |
| --- | --- | --- |
| **Tests** (`tests.yml`) | every pull request into `dev` or `main`; push to `dev` or `main` touching `app/**` (fills the caches) | For each of the six functions: `go vet` and `go test -race`. For the front: `npm ci`, lint, type check, tests. No access to Google Cloud. |
| **Terraform PR** (`terraform-pr.yml`) | every pull request into `dev` or `main` | For each of the six stacks: `terraform fmt -check`, `init`, `validate` and `plan`. A pull request into `dev` plans `dev` (informative, not blocking); a release pull request into `main` plans `prd` (required to pass). The plan changes nothing. |
| **Terraform Deploy Dev** (`terraform-deploy-dev.yml`) | by hand, from any branch | Deploys `dev`: `foundation`, `runners`, `serverless`, `frontend`, `observability`, then the site. A single stack can be chosen. Each stack runs `plan`, then `apply` of that exact plan. |
| **Terraform Deploy** (`terraform-deploy.yml`) | push of a tag `v*` | The release to `prd` (section 5). |
| **Deploy site** (`deploy-site.yml`) | called by Terraform Deploy Dev (a release runs the same script in its single job) | Runs `scripts/deploy_site.sh <env>`: the same script that can be run by hand. |
| **Smoke test** (`smoke-test.yml`) | called at the end of the two deploy workflows (dev: only when all stacks were deployed), or by hand | Runs `scripts/smoke_test.py --env <env>`: about 15 read-only checks of the environment, end to end. A failed first pass is retried once after 2 minutes. Reaches `prd` through the `prd-plan` environment (read-only, no approval). |
| **Terraform Destroy** (`terraform-destroy.yml`) | by hand | Destroys `frontend`, `serverless`, `runners`, `foundation` of one environment. The name of the environment must be typed twice to confirm. It does not touch `access` or `observability`. |
| **Load runners** (`load-runners.yml`) | by hand | Starts parallel jobs to show the runners scaling (see [scaling-demo.md](scaling-demo.md)). |
| **Runners cluster** (`runners-cluster.yml`) | by hand | Suspends (system pool at 0 nodes) or resumes the runners cluster of one environment, or shows its state. Queued jobs start after the resume (see [operations.md](operations.md#313-suspend-or-resume-the-runners-cluster)). |

Repository variables point jobs at the self-hosted runners (pods in the GKE cluster, one per job, none when idle) instead
of GitHub's; empty, a job falls back to `ubuntu-latest`. A release pull request into `main` uses the `prd` value, any
other the `dev` one.

| Variables | Scale set | Jobs |
| --- | --- | --- |
| `RUNNER_DEV`, `RUNNER_PRD` | `arc-runners-<env>` (official image) | the Terraform plans, the front tests |
| `RUNNER_GO_DEV`, `RUNNER_GO_PRD` | `arc-runners-<env>-go` (our image, with `gcc` for `-race`) | the Go tests |

The **apply** jobs always run on GitHub's runners (`ubuntu-latest`): the `foundation` and `runners` stacks create the
cluster that hosts the runners, so they cannot run inside it, and an apply cut by a Spot preemption would leave a stuck
state lock (see [decision 20](decisions.md#20-plans-and-tests-on-our-runners-applies-on-githubs-two-kinds-of-runners)).

The deployer account can be used only by a job bound to one of the GitHub environments listed in
`github_environments` of [`infra/access/<env>.tfvars`](../infra/access) (`dev` for the `dev` project, `prd` and `prd-plan`
for `prd`): a workflow without an environment, or a token from another repository, is refused.

**GitHub environments**

| Environment | Used by | Protection |
| --- | --- | --- |
| `dev` | plans of `dev`, Deploy Dev | none |
| `prd-plan` | plans of release pull requests | none (a plan changes nothing) |
| `prd` | Deploy (release) | **required reviewers**: a release waits for one approval (all its stacks and the site are one job) |

## 4. Testing on `dev`

Use `dev` to test a branch through the pipeline instead of a laptop:

1. Tell the team before applying (everybody shares `dev`).
2. In GitHub: Actions, **Terraform Deploy Dev**, **Run workflow**, choose your branch and the stack (`all` or one).
3. Read the plan of each job: anything it destroys may be a teammate's work.
4. Check the result (section 8).

From a terminal, for one stack:

```bash
cd infra/serverless && pwd                                   # check where you are
terraform init -backend-config=backends/dev.hcl
terraform plan -var-file=dev.tfvars -out=tfplan
terraform apply tfplan                                       # applies exactly the plan you read
```

Pitfalls met on this project:

- A saved plan **goes stale** as soon as anything changes (a pull, an edit, another apply): plan again before applying.
- Always check the directory first: an apply in the wrong stack is easy to do.
- Do not apply with `-target`: resources left out are not in the plan, and a later full plan may then try to delete them.
- `prd` is **never** applied by hand. A read-only `terraform plan -lock=false` on `prd` is fine for a check.

## 5. Releasing to `prd`

A release is a **signed tag** on `main`. It is made only when a feature works end to end on `dev`.

1. **Pull request** from `dev` into `main`, titled `release: vX.Y.Z`. Its Terraform plans (on `prd`) show what the release
   will change. Wait for the checks, get 1 approval, and merge with **Create a merge commit**.
2. **Tag the merge commit** on `main`:
   ```bash
   git switch main && git pull
   git log -1 --oneline          # check that this is the merge commit you expect
   git tag -s vX.Y.Z -m "vX.Y.Z"
   git push origin vX.Y.Z
   ```
3. **The pipeline starts.** First a job checks that the tagged commit is on `main` (a tag on another branch is refused). Then
   a single job, `deploy (prd)`, waits for an approval of the `prd` reviewers and applies `foundation`, `runners`,
   `serverless`, `frontend` and `observability` **one at a time** (one step each: plan, then apply of that plan), then
   deploys the site. Finally the **smoke test** checks `prd` end to end (read-only, no approval).
4. **Approve once** in the run page (Review deployments, tick `prd`, Approve and deploy). The plans to read before are
   those of the release pull request; each step of the job prints its plan again.
5. **Read the smoke test** (last job of the run): its table lists each check as PASS, FAIL or SKIP. A red smoke test means
   the release is deployed but `prd` is not healthy: see [operations.md](operations.md). Section 8 lists what it does not
   cover.

Rules and lessons:

- Tag the **merge commit that was just created on `main`**, after the merge. A tag made before the merge points to an
  older commit and would deploy old code. Look at the commit with `git log -1` before tagging.
- If a run was started by mistake, **cancel it before approving** anything (`gh run cancel <id>`). Nothing is deployed
  until the run is approved, and runs are queued (one at a time per environment), so a wrong run blocks the right one.
- There is no automatic rollback. To undo a release, revert the change on `dev`, release again as a new `PATCH` version, and
  read the plan. Re-running an **older** tag is not a rollback: Terraform would plan to destroy what was added since.
- If a stack fails midway, fix the cause and re-run the failed job of the same run: the stacks already applied plan no
  change, the others apply only what is missing.

## 6. Manual steps

Some things cannot or should not be automated:

| When | Step | Why |
| --- | --- | --- |
| New environment | `scripts/new_env.sh <env> <project_id>` creates the `<env>.tfvars` and `backends/<env>.hcl` files from `dev`'s. Then `scripts/bootstrap_env.sh <env> --reviewer <login>` creates the state bucket if needed, applies `access`, and creates the GitHub environment with its variables and reviewers. | the pipelines need an identity and a state to exist first |
| Each environment | Apply **`access`** by hand when its roles change. A new role must be applied **before** the release that needs it. | `access` holds the deployer's rights, so the deployer cannot apply it (for instance the monitoring roles had to be applied on `prd` before the `observability` stack) |
| Each project, once | In the Cloud console, open the Trace Explorer and click **Enable trace storage**. | traces are refused until this is done (the API answers "trace bucket not found") |
| Each environment | In `<env>.tfvars` set `discord_public_key` (public by nature) and `admin_role_ids`. | the proxy checks signatures with the key; `/admin` needs a role |
| Each environment | In the GitHub environment set the variable `DISCORD_CLIENT_ID` (public). | the front is built with it |
| Each environment | In the Discord developer portal set the **Interactions Endpoint URL** to the gateway address + `/discord`. | one Discord application has only one URL: today it can point to one environment at a time |
| After the first deployment, and when the palette changes | Run `scripts/register_discord_commands.sh`: the bot token is typed in (hidden), never given to a tool or stored. | Discord keeps its own list of commands |

## 7. Known issues

- **An alert on a brand-new log metric fails once.** The `observability` stack creates log-based metrics and then alert
  policies that use them. On a new environment, Cloud Monitoring answers `404 Cannot find metric … it could take up to 10
  minutes` for the alert created a few seconds after its metric. Wait about 10 minutes and re-run the failed job. (It
  happened on `prd` for `v0.4.1`.) A fix would add an explicit delay between the two in Terraform.
- **`gateway-warmer` shows a permanent change** in the plan (`retry_count = 0`): Google does not keep the value. It has
  no effect.
- **`access` is applied by hand on `dev` and `prd`**, so a pipeline can never fix its own permissions.

## 8. Checking a deployment

The deploy workflows end with `scripts/smoke_test.py`, which runs most of these checks; it can also be run by hand from the
root of the repository (`python3 scripts/smoke_test.py --env <env>`), or from Actions → **Smoke test**. What it does not
check: the plan (no drift), the dashboard and the alert policies.

```bash
# Every service is ready
gcloud run services list --region europe-west1 --project <project>

# The gateway answers (no key needed): {"status":"ok"}
curl -s https://<gateway>/discord

# The key is required: 401 without it
curl -s -o /dev/null -w "%{http_code}\n" "https://<gateway>/pixel?x=1&y=1"

# The front answers: 200
curl -s -o /dev/null -w "%{http_code}\n" https://<front>/

# No difference between the code and the cloud (read-only; use -lock=false on prd)
cd infra/serverless && terraform plan -var-file=<env>.tfvars -lock=false
```

Then in the console: the two Scheduler jobs are enabled, the dashboard `Pixel canvas : vue d'ensemble` exists, and the six
alert policies are listed. The addresses of each environment are in the [README](README.md#environments).

## 9. Source files

| Topic | Files |
| --- | --- |
| The pipelines | [`terraform-pr.yml`](../.github/workflows/terraform-pr.yml), [`terraform-deploy.yml`](../.github/workflows/terraform-deploy.yml), [`terraform-deploy-dev.yml`](../.github/workflows/terraform-deploy-dev.yml), [`terraform-destroy.yml`](../.github/workflows/terraform-destroy.yml), [`deploy-site.yml`](../.github/workflows/deploy-site.yml), [`tests.yml`](../.github/workflows/tests.yml), [`load-runners.yml`](../.github/workflows/load-runners.yml), [`runners-cluster.yml`](../.github/workflows/runners-cluster.yml) |
| OIDC and the deployer's rights | [`infra/access/main.tf`](../infra/access/main.tf) |
| Network and cluster | [`infra/foundation/`](../infra/foundation) |
| Self-hosted runners | [`infra/runners/main.tf`](../infra/runners/main.tf), [`infra/runners/image/Dockerfile`](../infra/runners/image/Dockerfile), [`scripts/build_runner_image.sh`](../scripts/build_runner_image.sh) |
| The application's infrastructure | [`infra/serverless/`](../infra/serverless) (see [architecture, section 6.4](architecture.md#64-infrastructure-infra)) |
| The front's service and registry | [`infra/frontend/main.tf`](../infra/frontend/main.tf) |
| Monitoring as code | [`infra/observability/`](../infra/observability) |
| Values of an environment | `infra/<stack>/dev.tfvars`, `infra/<stack>/prd.tfvars`, `infra/<stack>/backends/<env>.hcl` |
| Creating an environment | [`scripts/new_env.sh`](../scripts/new_env.sh), [`scripts/bootstrap_env.sh`](../scripts/bootstrap_env.sh) |
| Building and deploying the front | [`scripts/deploy_site.sh`](../scripts/deploy_site.sh), [`app/frontend/Dockerfile`](../app/frontend/Dockerfile) |
| Registering the Discord commands | [`scripts/register_discord_commands.sh`](../scripts/register_discord_commands.sh) |
| Branches, commits, releases | [`dev-conventions.md`](dev-conventions.md) |

## 10. Related documents

- [Architecture](architecture.md): what gets deployed.
- [Development conventions](dev-conventions.md): the branching and release rules.
- [Operations](operations.md): what to do when something goes wrong after a deployment.

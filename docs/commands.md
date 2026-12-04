# Commands

The commands you will use most, grouped by what you want to do. Each one is a real command of this project; the details
and the reasons are in the documents linked at the end of each section.

Conventions used below: `<project>` is `servtkt-cloudnative-dev` or `servtkt-cloudnative-prd`, `<env>` is `dev` or `prd`, and
`<gateway>` is the address of the API gateway (section 2.1). The region is always `europe-west1`.

**Golden rule: `prd` is read, never written by hand.** Everything below is safe on `prd` unless it says otherwise; `prd`
changes only through a release (section 5).

## 1. Setup

```bash
gcloud auth login                              # your Google account
gcloud auth application-default login          # Terraform and the scripts use these credentials
gh auth login                                  # GitHub CLI (pull requests, workflows)
gcloud config set project servtkt-cloudnative-dev
```

Tools used by the project: `gcloud`, `terraform`, `gh`, Go (one module per function), Node (the front), Python 3
(the scripts, standard library only), Docker (to build the front image by hand).

## 2. Getting information

### 2.1 Addresses and keys

Run these in a stack folder that has been initialised (section 5.3). They read the Terraform outputs.

```bash
cd infra/serverless
terraform output -raw gateway_url              # the API gateway
terraform output -raw snapshots_bucket         # the bucket of tiles and snapshots
cd ../frontend
terraform output -raw site_url                 # the front
```

The API key is a secret of convenience (it is in the front too, see [security.md](security.md)): do not print it in a shared
terminal. Use it inside a command instead:

```bash
GW=$(terraform -chdir=infra/serverless output -raw gateway_url)
KEY=$(terraform -chdir=infra/serverless output -raw api_key)
curl -s -H "x-api-key: $KEY" "$GW/pixel?x=10&y=20"      # read one pixel
```

### 2.2 Is everything up?

```bash
gcloud run services list --region europe-west1 --project <project>                      # 8 services, all ready
curl -s $GW/discord                                                                       # {"status":"ok"} : the gateway is awake
curl -s -o /dev/null -w "%{http_code}\n" "$GW/pixel?x=1&y=1"                              # 401 : the key is required
gcloud scheduler jobs list --location europe-west1 --project <project>                   # snapshot-every-5-minutes, gateway-warmer
gcloud storage cat gs://<project>-snapshots/meta/last_snapshot.json                       # generated_at: should be recent
```

The full health check, with what to expect, is in [operations.md](operations.md#1-health-check).

### 2.3 Logs

```bash
# the last errors, in every function
gcloud logging read 'resource.type="cloud_run_revision" severity>=ERROR' --project <project> --limit 20 --freshness 1h

# one function
gcloud logging read 'resource.labels.service_name="draw-pixel" severity>=WARNING' --project <project> --limit 20

# one request, through every function (the id comes from the X-Correlation-Id header or from any log line)
gcloud logging read 'jsonPayload.correlation_id="<id>"' --project <project> --limit 50 --format="value(timestamp,resource.labels.service_name,jsonPayload.message)"
```

More queries, and how to read a trace, are in [observability.md](observability.md).

### 2.4 Messages and files

```bash
# look at the failed messages (does not remove them)
gcloud pubsub subscriptions pull pixel-events-dlq-hold --project <project> --limit 5

# the tiles and snapshots
gcloud storage ls gs://<project>-snapshots/tiles/ | head
gcloud storage ls gs://<project>-snapshots/snapshots/ | tail
```

### 2.5 What is deployed, and what would change

```bash
gcloud run revisions list --service draw-pixel --region europe-west1 --project <project>   # the revisions of a function
git log --oneline -10 main                                                                 # what is released
gh run list --limit 10                                                                     # the latest pipeline runs
gh run view <run-id> --log-failed                                                          # why a run failed
cd infra/serverless && terraform plan -var-file=<env>.tfvars -lock=false                   # read-only difference with the cloud
```

## 3. Testing the code

```bash
# a function (one Go module each: proxy, draw_pixel, admin_cmd, get_pixel, render_grid, create_snapshot)
cd app/functions/proxy
go vet ./... && go test -race ./...

# the front
cd app/frontend
npm ci
npm run lint && npm run typecheck && npm test
npm run dev                                    # http://localhost:3000 (needs .env, see .env.example)

# the replay tool
python3 -m unittest scripts/test_replay_dlq.py

# the Terraform files
cd infra/serverless
terraform fmt -check -recursive
terraform init -backend=false && terraform validate
```

The same checks run in the pull request ([`tests.yml`](../.github/workflows/tests.yml), [`terraform-pr.yml`](../.github/workflows/terraform-pr.yml)).

## 4. Working with Git

```bash
git switch dev && git pull                                  # start from an up-to-date dev
git switch -c fix/18-proxy-timeout                          # <type>/<issue number>-<short name>
git add <files>                                             # never `git add .`
git commit -S -m "fix(proxy): answer within 3 seconds"      # commits must be signed
git push -u origin fix/18-proxy-timeout
gh pr create --base dev                                     # then wait for the checks and a review
```

If `dev` moved while you were working, bring it into your branch with `git merge dev` (not `git pull` after a rebase of a
branch that is already pushed). The branch names, commit format and pull request rules are in
[dev-conventions.md](dev-conventions.md).

## 5. Deploying

### 5.1 To `dev` (from any branch)

```bash
gh workflow run "Terraform Deploy Dev" --ref <your-branch> -f stack=all
gh run watch                                               # follow it
```

`stack` can be `all` (foundation, runners, serverless, frontend, observability, then the site) or a single stack. Tell the
team before applying, so that nobody overwrites the work of another person on `dev`.

### 5.2 The front only

```bash
DISCORD_CLIENT_ID=<id> ./scripts/deploy_site.sh <env>                       # from your machine (add --build-only to only build)
```

The pipelines run the same script: *Terraform Deploy Dev* with `stack=all` deploys the site to `dev`, and a release deploys
it to `prd` after the stacks (Deploy Dev calls [`deploy-site.yml`](../.github/workflows/deploy-site.yml), a release runs the
script in its own job; neither is started by hand).

### 5.3 From your machine, a stack of `dev`

Only when a pipeline is not suitable (a quick check). `prd` is never applied by hand.

```bash
cd infra/serverless
terraform init -backend-config=backends/dev.hcl
terraform plan -var-file=dev.tfvars -out=tfplan             # read it
terraform apply tfplan                                      # applies exactly the plan you read
```

Never commit `tfplan`, `.terraform/` or `.build/`.

### 5.4 To `prd` (a release)

Only on request, through a pull request, a signed tag and one approval.

```bash
gh pr create --base main --head dev --title "release: v0.4.2"            # review the Terraform plans on prd, 1 approval, merge commit
git switch main && git pull
git log -1 --oneline                                                      # check that this is the merge commit you expect
git tag -s v0.4.2 -m "v0.4.2"
git push origin v0.4.2                                                    # starts the pipeline: approve it once in the run page
gh run cancel <run-id>                                                    # a run started by mistake: cancel it BEFORE approving
```

The whole procedure, and the rules (tag the merge commit, no automatic rollback), are in
[deployment.md](deployment.md#5-releasing-to-prd).

## 6. Discord

```bash
# show what would be registered, without sending anything
./scripts/register_discord_commands.sh --dry-run

# register on one server (immediate: use it to test)
APP_ID=<application id> GUILD_ID=<server id> ./scripts/register_discord_commands.sh

# register globally (up to an hour to appear)
APP_ID=<application id> ./scripts/register_discord_commands.sh
```

The bot token is typed in, hidden, when the script asks for it. Never put it on the command line, in a file or in a chat.
The registration **replaces the whole list**: a command that is not in the script is deleted from Discord. The commands
themselves are described in [api.md](api.md).

## 7. Operating

```bash
# take a snapshot now (a full one rebuilds every tile)
gcloud pubsub topics publish snapshot --project <project> --message='{"full": true}'

# wake the gateway, or check that its warm-up runs
gcloud scheduler jobs run gateway-warmer --location europe-west1 --project <project>
gcloud scheduler jobs describe gateway-warmer --location europe-west1 --project <project>

# replay the messages that failed (look first, then replay)
scripts/replay_dlq.py --queue pixel --env dev --dry-run
scripts/replay_dlq.py --queue pixel --env dev
scripts/replay_dlq.py --queue snapshot --env dev --max 500 --yes

# a stack is locked by an interrupted run (never while a run is in progress)
terraform force-unlock <lock id>
```

What to do for each symptom is in [operations.md](operations.md#3-runbook).

## 8. Testing everything

```bash
# a minute, writes nothing, safe on prd: services, jobs, gateway, key, CORS, signature, front, dead-letter queue
scripts/smoke_test.py --env dev
scripts/smoke_test.py --env prd

# scalability, by steps, with a PASS / FAIL verdict (dev only: it writes test pixels, then deletes them)
scripts/scale_test.py --env dev                                     # standard profile (~12 min): write, read, mixed
scripts/scale_test.py --env dev --profile quick                     # ~5 min
scripts/scale_test.py --env dev --profile full                      # up to 150 000 pixels (~25 min)
scripts/scale_test.py --env dev --scenario read --no-report         # reads only, read-only, no waiting for Monitoring

# one measurement at a time
scripts/load_test.py queue --env dev --users 2000 --per-user 5      # pixels straight into the queue
scripts/load_test.py http  --env dev --target pixel --concurrency 40 --seconds 30
scripts/load_test.py cleanup --env dev                              # removes the test pixels (users `load-*`)

python3 -m unittest scripts/test_scale_test.py scripts/test_replay_dlq.py    # the scripts' own tests
```

`smoke_test.py` answers "is it healthy?"; `scale_test.py` answers "how much can it take, and where does it give up?". It fails a
step when pixels are missing, when more than 1 % of the reads fail, or when the read p95 exceeds 3 s (`--max-error-rate`,
`--max-p95-ms`), and it exits with 1. `scale_test.py`, `load_test.py` and `replay_dlq.py` refuse `prd` unless you add
`--i-know-this-is-prd`: do not. Tell the team before a write test, since it occupies `dev`. The results we measured are in
[observability.md](observability.md).

## 9. Environments

```bash
./scripts/new_env.sh staging servtkt-cloudnative-staging 10.2.0.0/16        # creates the tfvars and backend files from dev's
./scripts/bootstrap_env.sh <env> --check                                     # read-only: says what is missing
./scripts/bootstrap_env.sh <env> --reviewer <github login>                   # state bucket, `access` stack, GitHub environment

gh workflow run "Terraform Destroy" -f env=dev -f confirm=dev               # destroys an environment (its name typed twice); only on request
```

## 10. Source files

| Subject | Files |
| --- | --- |
| Pipelines (`gh workflow run`) | [`terraform-deploy-dev.yml`](../.github/workflows/terraform-deploy-dev.yml), [`terraform-deploy.yml`](../.github/workflows/terraform-deploy.yml), [`deploy-site.yml`](../.github/workflows/deploy-site.yml), [`terraform-destroy.yml`](../.github/workflows/terraform-destroy.yml), [`terraform-pr.yml`](../.github/workflows/terraform-pr.yml), [`tests.yml`](../.github/workflows/tests.yml) |
| Terraform outputs | [`infra/serverless/outputs.tf`](../infra/serverless/outputs.tf), [`infra/frontend/outputs.tf`](../infra/frontend/outputs.tf) |
| Front deployment | [`scripts/deploy_site.sh`](../scripts/deploy_site.sh) |
| Discord registration | [`scripts/register_discord_commands.sh`](../scripts/register_discord_commands.sh) |
| Replaying failed messages | [`scripts/replay_dlq.py`](../scripts/replay_dlq.py), [`scripts/test_replay_dlq.py`](../scripts/test_replay_dlq.py) |
| Smoke test, scalability test, load test | [`scripts/smoke_test.py`](../scripts/smoke_test.py), [`scripts/scale_test.py`](../scripts/scale_test.py), [`scripts/load_test.py`](../scripts/load_test.py), [`scripts/test_scale_test.py`](../scripts/test_scale_test.py) |
| New environments | [`scripts/new_env.sh`](../scripts/new_env.sh), [`scripts/bootstrap_env.sh`](../scripts/bootstrap_env.sh) |
| Gateway, scheduler jobs, queues | [`infra/serverless/warmer.tf`](../infra/serverless/warmer.tf), [`infra/serverless/messaging.tf`](../infra/serverless/messaging.tf), [`infra/serverless/snapshots.tf`](../infra/serverless/snapshots.tf) |

## 11. Related documents

[deployment.md](deployment.md) · [operations.md](operations.md) · [observability.md](observability.md) ·
[dev-conventions.md](dev-conventions.md) · [api.md](api.md) · [security.md](security.md)

#!/usr/bin/env bash
#
# build_runner_image.sh: builds and pushes the image of the Go test runners (infra/runners/image/Dockerfile) for one
# environment, unless that exact image is already in the registry.
#
# WHAT IT DOES
#   1. Computes the image tag the runners stack expects: the first 12 hex digits of the Dockerfile's SHA-256
#      (same formula as local.go_image_tag in infra/runners/main.tf). A changed Dockerfile means a new tag.
#   2. If <region>-docker.pkg.dev/<project>/runner-images/go-runner:<tag> already exists: nothing to do.
#   3. Otherwise builds it, checks it (gcc compiles a program, the runner agent starts), and pushes it.
#
# The deploy workflows run it in the runners stack's job, before the plan, so the scale set never points at an image
# that does not exist. The registry is created by the foundation stack, which must be applied first.
#
# USAGE
#   ./scripts/build_runner_image.sh <env> [--build-only]
#   --build-only: builds and checks the image locally, pushes nothing.
#
# PREREQUISITES
#   docker, and gcloud logged in (in CI: the credentials of the auth action). The registry access token goes through
#   docker login's standard input, never as an argument or in a file.

set -euo pipefail

die() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}
info() { printf '%s\n' "$*"; }

[ $# -ge 1 ] || die "usage: $0 <env> [--build-only]"
ENV="$1"
BUILD_ONLY=0
[ "${2:-}" = "--build-only" ] && BUILD_ONLY=1
[[ "$ENV" =~ ^[a-z][a-z0-9]{1,9}$ ]] || die "invalid env: $ENV"

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DOCKERFILE="$ROOT/infra/runners/image/Dockerfile"
TFVARS="$ROOT/infra/runners/$ENV.tfvars"
[ -f "$TFVARS" ] || die "infra/runners/$ENV.tfvars missing: environment $ENV does not exist"
command -v docker >/dev/null || die "docker is required"
[ "$BUILD_ONLY" = 1 ] || command -v gcloud >/dev/null || die "gcloud is required"

tfvar() { awk -F'"' -v k="$1" '$1 ~ "^"k"[[:space:]]*=" {print $2; exit}' "$TFVARS"; }
PROJECT_ID="$(tfvar project_id)"
REGION="$(tfvar region)"
[ -n "$PROJECT_ID" ] && [ -n "$REGION" ] || die "project_id or region not found in infra/runners/$ENV.tfvars"

# --- 1. tag ---------------------------------------------------------------------------------------------------
TAG="$(shasum -a 256 "$DOCKERFILE" | cut -c1-12)"
IMAGE="${REGION}-docker.pkg.dev/${PROJECT_ID}/runner-images/go-runner:${TAG}"
info "Go runner image: $IMAGE"

# --- 2. already there? ------------------------------------------------------------------------------------------
if [ "$BUILD_ONLY" = 0 ] && gcloud artifacts docker images describe "$IMAGE" --quiet >/dev/null 2>&1; then
  info "Already in the registry: nothing to build."
  exit 0
fi

# --- 3. build, check, push --------------------------------------------------------------------------------------
info "Building..."
docker build --platform linux/amd64 -t "$IMAGE" "$(dirname "$DOCKERFILE")"

info "Checking the image..."
# (the official image makes the runner agent print its own logs to stdout: turned off for this check)
docker run --rm --platform linux/amd64 -e ACTIONS_RUNNER_PRINT_LOG_TO_STDOUT=0 --entrypoint bash "$IMAGE" -c '
  set -e
  printf "int main(void) { return 0; }\n" | gcc -x c - -o /tmp/check && /tmp/check
  gcc --version | head -n 1
  echo "runner $(/home/runner/bin/Runner.Listener --version)"
' || die "the image does not work: not pushed"

if [ "$BUILD_ONLY" = 1 ]; then
  info "Build and check passed (--build-only: nothing pushed)."
  exit 0
fi

info "Pushing..."
gcloud auth print-access-token | docker login -u oauth2accesstoken --password-stdin "${REGION}-docker.pkg.dev" >/dev/null
docker push "$IMAGE"
info "Pushed: $IMAGE"

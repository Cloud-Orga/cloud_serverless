# Image of the Go test runners (scale set arc-runners-<env>-go): the official runner image plus a C compiler,
# which `go test -race` needs (cgo). Built and pushed by scripts/build_runner_image.sh.
#
# RUNNER_VERSION is the single source of the runner version: the runners stack reads it here to pin the official
# image of the other scale set too. GitHub stops sending jobs to a runner 30 days after a newer release
# (https://github.com/actions/runner/releases), so bump it within 30 days of each release.
# Any change to this file changes the image tag (a hash of this file): the next deployment rebuilds and rolls it out.
ARG RUNNER_VERSION=2.338.2

FROM ghcr.io/actions/actions-runner:${RUNNER_VERSION}

USER root

RUN apt-get update \
    && apt-get install -y --no-install-recommends gcc libc6-dev \
    && rm -rf /var/lib/apt/lists/*

USER runner

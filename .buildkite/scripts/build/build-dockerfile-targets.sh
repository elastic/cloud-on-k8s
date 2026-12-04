#!/usr/bin/env bash

# Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
# or more contributor license agreements. Licensed under the Elastic License 2.0;
# you may not use this file except in compliance with the Elastic License 2.0.

# Build every target of build/Dockerfile with an empty license public key, so that
# breakages (base image, build tags, ...) are caught before merge. Images are built
# locally and never pushed. The only credentials needed are the ones to pull the
# base images from docker.elastic.co.

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")"; pwd)/../../.."

source "$ROOT/.buildkite/scripts/common/lib.sh"

# Build for the platform of the host to avoid slow emulation.
BUILD_PLATFORM="${BUILD_PLATFORM:-linux/$(common::arch)}"
LICENSE_PUBKEY="eck-license-pubkey.key"

# <image tag>:<Dockerfile target>:<make build recipe>
FLAVORS=(
    "eck:static:go-build"
    "eck-fips:static:go-build-fips"
    "eck-ubi:ubi:go-build"
    "eck-ubi-fips:ubi:go-build-fips"
)

main() {
    # base images are pulled from docker.elastic.co
    "$ROOT/hack/docker.sh" -l docker.elastic.co/wolfi/static

    # the Dockerfile copies the license public key from the build directory
    : > "$ROOT/build/$LICENSE_PUBKEY"
    trap 'rm -f "$ROOT/build/$LICENSE_PUBKEY"' EXIT

    local flavor tag target recipe
    for flavor in "${FLAVORS[@]}"; do
        IFS=: read -r tag target recipe <<< "$flavor"
        echo "# -- building image eck:$tag (target=$target recipe=$recipe platform=$BUILD_PLATFORM)"
        make -C "$ROOT" \
            DOCKER_BUILD_TARGET="$target" \
            BUILD_PLATFORM="$BUILD_PLATFORM" \
            OPERATOR_IMAGE="eck:$tag" \
            LICENSE_PUBKEY="$LICENSE_PUBKEY" \
            MAKE_BUILD_RECIPE="$recipe" \
            docker-build-operator
    done
}

main

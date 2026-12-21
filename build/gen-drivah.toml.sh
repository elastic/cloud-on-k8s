#!/bin/bash

# Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
# or more contributor license agreements. Licensed under the Elastic License 2.0;
# you may not use this file except in compliance with the Elastic License 2.0.

# Prepare Dockerfile(s) and drivah.toml(s) to build ECK operator container image(s).

set -euo pipefail

HERE="$(cd "$(dirname "$0")"; pwd)"
ROOT="$HERE/.."

source "$ROOT/.buildkite/scripts/common/lib.sh"

retry() { "$ROOT/hack/retry.sh" 5 "$@"; }

: "$IMAGE_NAME"
: "$IMAGE_TAG"
: "$BUILD_FLAVORS"

ARCH=$(common::arch)
SHA1=$(common::sha1)
VERSION=$(common::version)

SNAPSHOT=true
GO_TAGS=${GO_TAGS-release}
LICENSE_PUBKEY=license.key

# Remote queried to list the release tags.
GIT_REMOTE=${GIT_REMOTE:-origin}

# Reads versions (X.Y.Z) from stdin, one per line, and prints the highest one.
highest_version() {
    sort -t. -k1,1n -k2,2n -k3,3n | tail -n1
}

# Prints the highest final release version (X.Y.Z, without 'v' prefix) that is tagged in the remote repository.
# The build candidate and pre-release tags (e.g. v1.2.3-bc1) are not final releases.
# Fails if the tags cannot be listed or if there is no final release tag.
highest_released_version() {
    local refs highest
    refs=$(retry git ls-remote --tags --refs "$GIT_REMOTE") || return 1
    # the versions are sorted here and not by git, which sorts the tags with a 'v' prefix apart from the others
    highest=$(sed -nE 's|^.*refs/tags/v?([0-9]+\.[0-9]+\.[0-9]+)$|\1|p' <<< "$refs" | highest_version)
    if [[ -z "$highest" ]]; then
        echo "error: no final release tag found in the remote '$GIT_REMOTE'" >&2
        return 1
    fi
    echo "$highest"
}

# Prints the floating tag that follows the most recent build of the current trigger.
# Prints nothing for a final release that is lower than the highest released version (e.g. a
# patch release of a previous minor), so that it does not take the 'latest' tag over.
# Fails if the release tags cannot be listed, rather than guessing.
latest_stable_tag() {
    local highest
    case "${TRIGGER:-}" in
        merge-xyz) echo next-release-latest ;;
        tag-bc)    echo bc-latest ;;
        tag-final)
            highest=$(highest_released_version) || return 1
            # 'latest' unless a higher version is already released
            if [[ "$(printf '%s\n' "$highest" "$IMAGE_TAG" | highest_version)" == "$IMAGE_TAG" ]]; then
                echo latest
            else
                echo "# -- skip the 'latest' tag: $IMAGE_TAG is lower than the highest released version ($highest)" >&2
            fi
        ;;
        *)         echo latest ;;
    esac
}

generate_drivah_config() {
    local name=$1
    local tag=$2
    local go_tags=$3
    local license_pubkey=$4
    local make_build_recipe=$5
    local image_target=$6

    local additional_tags=""
    # add 'stable' tag without sha1 for snapshots
    if [[ "$tag" =~ "SNAPSHOT" ]]; then
        additional_tags+=",\"${tag/-$SHA1/}-${ARCH}\""
    fi
    if [[ -n "$LATEST_STABLE_TAG" ]]; then
        additional_tags+=",\"${LATEST_STABLE_TAG}-${ARCH}\""
    fi

cat <<END
[container.image]
names = ["${name}"]
tags = ["${tag}-${ARCH}"${additional_tags}]
build_context = "../../"

[container.image.build_args]
VERSION = "${VERSION}"
SHA1 = "${SHA1}"
GO_TAGS = "${go_tags}"
SNAPSHOT = "${SNAPSHOT}"
LICENSE_PUBKEY = "$license_pubkey"
MAKE_BUILD_RECIPE = "${make_build_recipe}"

[docker]
build_flags = ["--target=${image_target}"]

[buildah]
build_flags = ["--target=${image_target}"]
END
}

main() {
    echo "# -- gen-drivah-config BUILD_FLAVORS=$BUILD_FLAVORS TRIGGER=${TRIGGER:-}"

    echo "# -- temporary verify git ls-remote works on buildkite : $(highest_released_version)"

    # disable SNAPSHOT for tags
    tag_pattern="^[0-9]+\.[0-9]+\.[0-9]+"
    if [[ "$IMAGE_TAG"  =~ $tag_pattern ]]; then
        SNAPSHOT=false
    fi

    # computed once: it requires a call to the remote repository for final releases
    LATEST_STABLE_TAG=$(latest_stable_tag)

    # delete only dirs
    find "$HERE" -maxdepth 1 -mindepth 1 -type d -exec rm -rf '{}' \;

    # initialize file to share list of images for CVE scan and signing
    true > images-to-scan.txt
    true > images-to-sign.txt

    IFS=","; for flavor in $BUILD_FLAVORS; do

        # default vars reset at each iteration
        go_tags=$GO_TAGS
        license_pubkey=$LICENSE_PUBKEY
        make_build_recipe='go-build'
        image_target='static'

        name="$IMAGE_NAME"
        tag="$IMAGE_TAG"

         # dev build without public license key
        if [[ "$flavor" == "dev" ]]; then
            go_tags=
            echo "fake empty license" > "$HERE/$LICENSE_PUBKEY"
        fi
        # DEV license public key build
        if [[ "$flavor" =~ -dev ]]; then
            tag="$tag-dev"
            license_pubkey=dev-license.key
            BUILD_LICENSE_PUBKEY=dev
        fi
        # UBI build
        if [[ "$flavor" =~ -ubi ]]; then
            name="$name-ubi"
            image_target='ubi'
        fi
        # FIPS build
        if [[ "$flavor" =~ -fips ]]; then
            name="$name-fips"
            # Go native FIPS build
            make_build_recipe='go-build-fips'
        fi

        # write the image name with the latest stable tag (except the 'dev' flavor) for CVE scan,
        # or with the image tag when the latest stable tag is not pushed
        if [[ ! "$flavor" =~ -dev ]]; then
            echo "$name:${LATEST_STABLE_TAG:-$tag}" >> images-to-scan.txt
        fi

        # write the image name for signing (using the multi-arch manifest)
        echo "$name:${tag}" >> images-to-sign.txt

        # fetch public license key
        if [[ ! -f "$HERE/$license_pubkey" ]]; then
            prefix="${BUILD_LICENSE_PUBKEY:+$BUILD_LICENSE_PUBKEY-}" # add "-" suffix
            retry vault read -field="${prefix}pubkey" secret/ci/elastic-cloud-on-k8s/license \
                | base64 --decode > "$HERE/$license_pubkey"
        fi

        # generate drivah.toml and copy Dockerfile
        echo "# -- build: $name:$tag"
        mkdir -p "$HERE/$flavor"
        generate_drivah_config "$name" "$tag" "$go_tags" "$license_pubkey" "$make_build_recipe" "$image_target" > "$HERE/$flavor/drivah.toml"
        cp -f "${HERE}/Dockerfile" "$HERE/$flavor/Dockerfile"

    done

    if [[ "${CI:-}" == true ]]; then
        buildkite-agent meta-data set images-to-scan "$(cat images-to-scan.txt)"
        buildkite-agent meta-data set images-to-sign "$(cat images-to-sign.txt)"
    fi
}

main

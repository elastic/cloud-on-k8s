#!/usr/bin/env bash

# Copyright Elasticsearch B.V. and/or licensed to Elasticsearch B.V. under one
# or more contributor license agreements. Licensed under the Elastic License 2.0;
# you may not use this file except in compliance with the Elastic License 2.0.

# Sources Buildkite Workload Identity Federation credentials for GCP and exports
# GOOGLE_APPLICATION_CREDENTIALS pointing to an external_account JSON file that
# impersonates the CI service account.
#
# - For gke* (Kubernetes pod agents where buildkite-agent is in PATH), configures
#   credential_source.executable so gcloud and gke-gcloud-auth-plugin request fresh
#   5-minute Buildkite OIDC tokens on demand (supports multi-hour e2e-run steps).
# - For ocp* (Docker-in-Docker steps where buildkite-agent only exists on the host),
#   writes a 2-hour OIDC token file under /tmp and exports GCP_WIF_DIR so the CI and
#   deployer-ocp containers see the credentials and token at the exact same path.
# - In both modes, installs an EXIT trap in the sourcing shell that deletes the credentials
#   directory when the step finishes (replacing any EXIT trap set before sourcing).
#
# Usage (must be sourced so exported variables persist in the step):
#   source .buildkite/scripts/test/auth-gcp-wif.sh
#
# Required environment variables:
#   E2E_PROVIDER               Must be set; authenticates only for gke* / ocp*.
# Optional environment variables:
#   GCP_WIF_TOKEN_LIFETIME     OIDC token lifetime in seconds for file mode (60-7200, default: 7200).

if ! (return 0 2>/dev/null); then
    echo "usage: source $0" >&2
    exit 1
fi

_eck_auth_gcp_wif() {
    case "${E2E_PROVIDER:-}" in
        gke*|ocp*) ;;
        "")
            echo "ERROR: E2E_PROVIDER must be set before sourcing auth-gcp-wif.sh" >&2
            return 1
            ;;
        *) return 0 ;;
    esac

    # Keep the GCP WIF target fixed in code so environment overrides cannot redirect
    # Buildkite OIDC tokens to another audience or inject characters into the JSON.
    local project_number="1014491842772"
    local pool="eck-buildkite-ci"
    local provider="buildkite"
    local service_account="k8s-operator-ci@elastic-cloud-dev.iam.gserviceaccount.com"
    local audience="//iam.googleapis.com/projects/${project_number}/locations/global/workloadIdentityPools/${pool}/providers/${provider}"

    if ! command -v buildkite-agent >/dev/null 2>&1; then
        echo "ERROR: buildkite-agent not found in PATH; cannot request Buildkite OIDC token" >&2
        return 1
    fi

    local wif_dir
    wif_dir="$(umask 077 && mktemp -d /tmp/eck-gcp-wif.XXXXXX)" || return 1
    local creds_file="${wif_dir}/credentials.json"
    local credential_source_json=""
    local mode=""

    case "${E2E_PROVIDER}" in
        gke*)
            mode="executable"
            local token_script="${wif_dir}/get-token.sh"
            if ! (
                umask 077
                {
                    printf '#!/usr/bin/env bash\nset -euo pipefail\n'
                    printf 'readonly AUDIENCE=%q\n' "$audience"
                    cat <<'EOF'
token=""
for attempt in 1 2 3; do
    # Suppress stderr: gcloud merges stderr into stdout before parsing the AIP-4117 JSON response,
    # so error text from a retried attempt would corrupt the JSON emitted by a later successful attempt.
    if token="$(buildkite-agent oidc request-token --audience "$AUDIENCE" --lifetime 300 2>/dev/null | tr -d '\r\n')" && [[ -n "$token" ]]; then
        printf '{"version":1,"success":true,"token_type":"urn:ietf:params:oauth:token-type:jwt","id_token":"%s","expiration_time":%d}\n' "$token" "$(($(date +%s) + 270))"
        exit 0
    fi
    if (( attempt < 3 )); then
        sleep $((attempt * 2))
    fi
done
echo '{"version":1,"success":false,"code":"1","message":"failed to request Buildkite OIDC token after 3 attempts"}'
exit 1
EOF
                } > "$token_script"
                chmod 0700 "$token_script"
            ); then
                echo "ERROR: failed to write GCP WIF token helper script" >&2
                rm -rf "$wif_dir"
                return 1
            fi

            # Fail fast if Buildkite OIDC token retrieval is not available on this agent.
            if ! "$token_script" >/dev/null; then
                echo "ERROR: failed to request Buildkite OIDC token for ${audience}" >&2
                rm -rf "$wif_dir"
                return 1
            fi

            credential_source_json=$(cat <<EOF
    "executable": {
      "command": "${token_script}",
      "timeout_millis": 30000
    }
EOF
)
            ;;

        ocp*)
            mode="file"
            local lifetime="${GCP_WIF_TOKEN_LIFETIME:-7200}"
            if [[ ! "$lifetime" =~ ^[0-9]+$ ]] || (( lifetime < 60 || lifetime > 7200 )); then
                echo "ERROR: GCP_WIF_TOKEN_LIFETIME must be an integer between 60 and 7200" >&2
                rm -rf "$wif_dir"
                return 1
            fi

            local token_file="${wif_dir}/token"
            if ! (
                umask 077
                buildkite-agent oidc request-token \
                    --audience "$audience" \
                    --lifetime "$lifetime" \
                    > "$token_file"
            ); then
                echo "ERROR: failed to request Buildkite OIDC token for ${audience}" >&2
                rm -rf "$wif_dir"
                return 1
            fi

            if [[ ! -s "$token_file" ]]; then
                echo "ERROR: Buildkite OIDC token file is empty" >&2
                rm -rf "$wif_dir"
                return 1
            fi

            credential_source_json=$(cat <<EOF
    "file": "${token_file}",
    "format": {
      "type": "text"
    }
EOF
)
            ;;
    esac

    if ! (
        umask 077
        cat <<EOF > "$creds_file"
{
  "universe_domain": "googleapis.com",
  "type": "external_account",
  "audience": "${audience}",
  "subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
  "token_url": "https://sts.googleapis.com/v1/token",
  "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/${service_account}:generateAccessToken",
  "credential_source": {
${credential_source_json}
  }
}
EOF
    ); then
        echo "ERROR: failed to write GCP external_account credentials file" >&2
        rm -rf "$wif_dir"
        return 1
    fi

    # Remove the credentials (and, in file mode, the live OIDC token) when the step shell exits.
    # The directory must outlive this script because gcloud reads it on demand for the rest of the step.
    # Note: this replaces any EXIT trap set by the calling step before sourcing this script.
    # shellcheck disable=SC2064 # expand wif_dir now: it is a function local
    trap "rm -rf $(printf '%q' "$wif_dir")" EXIT

    if [[ "$mode" == "executable" ]]; then
        # Required by gcloud and gke-gcloud-auth-plugin (invoked by kubectl/client-go during
        # e2e-run) to execute get-token.sh. Safe here because credentials.json is 0600 in a
        # 0700 temp dir and no other untrusted GCP credential files are loaded in these steps.
        # Note: assumes gke* runs directly on the K8s pod agent (not DinD), where buildkite-agent
        # is in PATH; if gke* ever moves to DinD (providersInDocker), switch it to file mode.
        export GOOGLE_EXTERNAL_ACCOUNT_ALLOW_EXECUTABLES=1
    else
        export GCP_WIF_DIR="$wif_dir"
    fi
    export GOOGLE_APPLICATION_CREDENTIALS="$creds_file"
    echo "Configured GCP Workload Identity Federation ${mode} credentials for ${service_account}"
}

_eck_auth_gcp_wif_rc=0
_eck_auth_gcp_wif || _eck_auth_gcp_wif_rc=$?
unset -f _eck_auth_gcp_wif
return "$_eck_auth_gcp_wif_rc"

#!/usr/bin/env bash
set -euo pipefail

# Verifies the immutable source and public Go-module artifact(s) for a release tag.
# Supports both root releases (vMAJOR.MINOR.PATCH, which also verify nested submodule
# telemetry/otlp/vMAJOR.MINOR.PATCH when telemetry/otlp/go.mod is present) and standalone
# submodule releases (telemetry/otlp/vMAJOR.MINOR.PATCH).
# Bash 3.2 compatible.

readonly ROOT_MODULE='github.com/abeta-dev/go-libs'
readonly SUBMODULE_DIR='telemetry/otlp'
readonly SUBMODULE_PATH="${ROOT_MODULE}/${SUBMODULE_DIR}"
readonly DEFAULT_REMOTE='origin'
readonly DEFAULT_PROXY='https://proxy.golang.org'
readonly DEFAULT_MANIFEST='release-manifest.json'

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

TAG="${1:-${GIT_TAG:-}}"
REMOTE="${RELEASE_REMOTE:-${GIT_REMOTE:-${DEFAULT_REMOTE}}}"
PROXY_URL="${GOPROXY_URL:-${DEFAULT_PROXY}}"
MANIFEST_PATH="${RELEASE_MANIFEST:-${DEFAULT_MANIFEST}}"

for command in go git curl python3; do
  command -v "${command}" >/dev/null || {
    echo "${command} must be available on PATH" >&2
    exit 1
  }
done

MODULE="${ROOT_MODULE}"
VERSION="${TAG}"
IS_SUBMODULE_TAG='false'
status='failed'
remote_tag_object=''
remote_commit=''
local_commit=''
proxy_zip_sha256=''
proxy_mod_sha256=''
module_sum=''
gomod_sum=''
submodules_json='[]'
error_message=''

write_manifest() {
  python3 - "${MANIFEST_PATH}" <<'PY'
import json
import os
import sys
from pathlib import Path

payload = {
    "module": os.environ["MANIFEST_MODULE"],
    "tag": os.environ["MANIFEST_TAG"],
    "version": os.environ["MANIFEST_VERSION"],
    "remote": os.environ["MANIFEST_REMOTE"],
    "proxy": os.environ["MANIFEST_PROXY"],
    "status": os.environ["MANIFEST_STATUS"],
    "remote_tag_object": os.environ["MANIFEST_REMOTE_TAG_OBJECT"],
    "remote_commit": os.environ["MANIFEST_REMOTE_COMMIT"],
    "local_commit": os.environ["MANIFEST_LOCAL_COMMIT"],
    "proxy_zip_sha256": os.environ["MANIFEST_PROXY_ZIP_SHA256"],
    "proxy_mod_sha256": os.environ["MANIFEST_PROXY_MOD_SHA256"],
    "module_sum": os.environ["MANIFEST_MODULE_SUM"],
    "gomod_sum": os.environ["MANIFEST_GOMOD_SUM"],
    "submodules": json.loads(os.environ.get("MANIFEST_SUBMODULES_JSON", "[]")),
    "error": os.environ["MANIFEST_ERROR"],
}
Path(sys.argv[1]).write_text(json.dumps(payload, indent=2, sort_keys=True) + "\n")
PY
}

finish() {
  local exit_code=$?
  if [[ ${exit_code} -eq 0 ]]; then
    status='passed'
  fi
  MANIFEST_MODULE="${MODULE}" \
  MANIFEST_TAG="${TAG}" \
  MANIFEST_VERSION="${VERSION}" \
  MANIFEST_REMOTE="${REMOTE}" \
  MANIFEST_PROXY="${PROXY_URL}" \
  MANIFEST_STATUS="${status}" \
  MANIFEST_REMOTE_TAG_OBJECT="${remote_tag_object}" \
  MANIFEST_REMOTE_COMMIT="${remote_commit}" \
  MANIFEST_LOCAL_COMMIT="${local_commit}" \
  MANIFEST_PROXY_ZIP_SHA256="${proxy_zip_sha256}" \
  MANIFEST_PROXY_MOD_SHA256="${proxy_mod_sha256}" \
  MANIFEST_MODULE_SUM="${module_sum}" \
  MANIFEST_GOMOD_SUM="${gomod_sum}" \
  MANIFEST_SUBMODULES_JSON="${submodules_json}" \
  MANIFEST_ERROR="${error_message}" \
  write_manifest
  chmod -R u+w "${tmp_dir:-}" 2>/dev/null || true
  rm -rf "${tmp_dir:-}" 2>/dev/null || true
  trap - EXIT
  exit "${exit_code}"
}
trap finish EXIT

if [[ -z "${TAG}" ]]; then
  error_message='usage: verify_release.sh [telemetry/otlp/]vMAJOR.MINOR.PATCH[-PRERELEASE]'
  echo "${error_message}" >&2
  exit 2
fi
if [[ "${TAG}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z][0-9A-Za-z.-]*)?$ ]]; then
  MODULE="${ROOT_MODULE}"
  VERSION="${TAG}"
  IS_SUBMODULE_TAG='false'
elif [[ "${TAG}" =~ ^telemetry/otlp/(v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z][0-9A-Za-z.-]*)?)$ ]]; then
  MODULE="${SUBMODULE_PATH}"
  VERSION="${BASH_REMATCH[1]}"
  IS_SUBMODULE_TAG='true'
else
  error_message="release tag must use vMAJOR.MINOR.PATCH or telemetry/otlp/vMAJOR.MINOR.PATCH (optional SemVer prerelease): ${TAG}"
  echo "${error_message}" >&2
  exit 2
fi

fail() {
  error_message="$1"
  echo "ERROR: ${error_message}" >&2
  exit 1
}

sha256() {
  if command -v sha256sum >/dev/null; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    fail 'either sha256sum or shasum -a 256 must be available'
  fi
}

fetch_with_retry() {
  local url="$1"
  local output="$2"
  local attempt=1
  local max_attempts=5
  local delay=1
  local curl_error_file="${tmp_dir}/curl-error"

  while (( attempt <= max_attempts )); do
    rm -f "${output}" "${curl_error_file}"
    if curl --fail --silent --show-error --location --retry 0 "${url}" -o "${output}" 2>"${curl_error_file}"; then
      return 0
    fi
    if (( attempt == max_attempts )); then
      error_message="unable to fetch ${url} after ${max_attempts} attempts: $(tr '\n' ' ' < "${curl_error_file}")"
      echo "ERROR: ${error_message}" >&2
      exit 1
    fi
    echo "Retrying ${url} in ${delay}s (attempt ${attempt}/${max_attempts}): $(tr '\n' ' ' < "${curl_error_file}")" >&2
    sleep "${delay}"
    delay=$((delay * 2))
    attempt=$((attempt + 1))
  done
}

download_module_with_retry() {
  local target_module="$1"
  local target_version="$2"
  local attempt=1
  local max_attempts=5
  local delay=1
  local module_cache
  local download_error_file="${tmp_dir}/go-download-error"

  module_json=''
  while (( attempt <= max_attempts )); do
    module_cache="${tmp_dir}/gomodcache-${attempt}"
    rm -rf "${module_cache}" "${download_error_file}"
    if module_json="$(GOWORK=off GOMODCACHE="${module_cache}" GOPROXY="${PROXY_URL}" go mod download -json "${target_module}@${target_version}" 2>"${download_error_file}")"; then
      chmod -R u+w "${module_cache}" 2>/dev/null || true
      rm -rf "${module_cache}"
      return 0
    fi
    chmod -R u+w "${module_cache}" 2>/dev/null || true
    rm -rf "${module_cache}"
    if (( attempt == max_attempts )); then
      echo "Go proxy resolution failed after ${max_attempts} attempts: $(tr '\n' ' ' < "${download_error_file}")" >&2
      return 1
    fi
    echo "Retrying Go proxy resolution in ${delay}s (attempt ${attempt}/${max_attempts}): $(tr '\n' ' ' < "${download_error_file}")" >&2
    sleep "${delay}"
    delay=$((delay * 2))
    attempt=$((attempt + 1))
  done
}

verify_module_artifact() {
  local target_module="$1"
  local target_tag="$2"
  local target_version="$3"
  local label="$4"

  local refs
  refs="$(git ls-remote --tags "${REMOTE}" "refs/tags/${target_tag}" "refs/tags/${target_tag}^{}")" || fail "cannot resolve ${target_tag} from remote ${REMOTE}"
  verified_remote_tag_object="$(printf '%s\n' "${refs}" | awk -v ref="refs/tags/${target_tag}" '$2 == ref {print $1; exit}')"
  verified_remote_commit="$(printf '%s\n' "${refs}" | awk -v ref="refs/tags/${target_tag}^{}" '$2 == ref {print $1; exit}')"
  [[ -n "${verified_remote_tag_object}" ]] || fail "remote ${REMOTE} does not contain ${target_tag}"
  # Lightweight tags do not have a peeled ^{} ref; in that case the ref itself is the commit.
  [[ -n "${verified_remote_commit}" ]] || verified_remote_commit="${verified_remote_tag_object}"

  verified_local_commit="$(git rev-parse --verify --quiet "refs/tags/${target_tag}^{}")" || fail "local checkout does not contain ${target_tag}"
  [[ "${verified_local_commit}" == "${verified_remote_commit}" ]] || fail "local ${target_tag} resolves to ${verified_local_commit}, but ${REMOTE} resolves to ${verified_remote_commit}"

  local head_commit
  head_commit="$(git rev-parse HEAD)"
  [[ "${head_commit}" == "${verified_local_commit}" ]] || fail "HEAD (${head_commit}) is not the ${target_tag} commit (${verified_local_commit})"

  local proxy_base="${PROXY_URL%/}/${target_module}/@v/${target_version}"
  local zip_file="${tmp_dir}/${label}.zip"
  local mod_file="${tmp_dir}/${label}.mod"
  fetch_with_retry "${proxy_base}.zip" "${zip_file}"
  fetch_with_retry "${proxy_base}.mod" "${mod_file}"
  verified_proxy_zip_sha256="$(sha256 "${zip_file}")"
  verified_proxy_mod_sha256="$(sha256 "${mod_file}")"

  if ! download_module_with_retry "${target_module}" "${target_version}"; then
    fail "Go could not resolve ${target_module}@${target_version}"
  fi
  verified_module_sum="$(printf '%s\n' "${module_json}" | sed -n 's/^[[:space:]]*"Sum": "\([^"]*\)".*/\1/p')"
  verified_gomod_sum="$(printf '%s\n' "${module_json}" | sed -n 's/^[[:space:]]*"GoModSum": "\([^"]*\)".*/\1/p')"
  [[ -n "${verified_module_sum}" && -n "${verified_gomod_sum}" ]] || fail "Go did not return checksums for ${target_module}@${target_version}"

  echo "OK: ${target_module}@${target_version} (tag ${target_tag})"
  echo "  remote tag object: ${verified_remote_tag_object}"
  echo "  tagged commit:     ${verified_remote_commit}"
  echo "  proxy zip SHA-256:  ${verified_proxy_zip_sha256}"
  echo "  proxy mod SHA-256:  ${verified_proxy_mod_sha256}"
  echo "  module sum:         ${verified_module_sum}"
  echo "  go.mod sum:         ${verified_gomod_sum}"
}

tmp_dir="$(mktemp -d)"

verify_module_artifact "${MODULE}" "${TAG}" "${VERSION}" "primary"
remote_tag_object="${verified_remote_tag_object}"
remote_commit="${verified_remote_commit}"
local_commit="${verified_local_commit}"
proxy_zip_sha256="${verified_proxy_zip_sha256}"
proxy_mod_sha256="${verified_proxy_mod_sha256}"
module_sum="${verified_module_sum}"
gomod_sum="${verified_gomod_sum}"

# For root releases (vX.Y.Z), enforce dual-tag publication of nested telemetry/otlp submodule
# whenever telemetry/otlp/go.mod exists at HEAD so go get .../telemetry/otlp@vX.Y.Z never 404s.
if [[ "${IS_SUBMODULE_TAG}" == 'false' && -f "${SUBMODULE_DIR}/go.mod" ]]; then
  sub_tag="${SUBMODULE_DIR}/${VERSION}"
  verify_module_artifact "${SUBMODULE_PATH}" "${sub_tag}" "${VERSION}" "telemetry-otlp"
  submodules_json="$(
    SUB_MODULE="${SUBMODULE_PATH}" \
    SUB_TAG="${sub_tag}" \
    SUB_VERSION="${VERSION}" \
    SUB_REMOTE_TAG_OBJECT="${verified_remote_tag_object}" \
    SUB_REMOTE_COMMIT="${verified_remote_commit}" \
    SUB_LOCAL_COMMIT="${verified_local_commit}" \
    SUB_PROXY_ZIP_SHA256="${verified_proxy_zip_sha256}" \
    SUB_PROXY_MOD_SHA256="${verified_proxy_mod_sha256}" \
    SUB_MODULE_SUM="${verified_module_sum}" \
    SUB_GOMOD_SUM="${verified_gomod_sum}" \
    python3 - <<'PY'
import json, os
print(json.dumps([{
    "module": os.environ["SUB_MODULE"],
    "tag": os.environ["SUB_TAG"],
    "version": os.environ["SUB_VERSION"],
    "remote_tag_object": os.environ["SUB_REMOTE_TAG_OBJECT"],
    "remote_commit": os.environ["SUB_REMOTE_COMMIT"],
    "local_commit": os.environ["SUB_LOCAL_COMMIT"],
    "proxy_zip_sha256": os.environ["SUB_PROXY_ZIP_SHA256"],
    "proxy_mod_sha256": os.environ["SUB_PROXY_MOD_SHA256"],
    "module_sum": os.environ["SUB_MODULE_SUM"],
    "gomod_sum": os.environ["SUB_GOMOD_SUM"],
}], sort_keys=True))
PY
  )"
fi

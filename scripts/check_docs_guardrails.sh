#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# Automated PR Documentation, llms.txt, CodeGraph & Path-Agnostic Guardrails
#
# Enforced automatically on every PR via scripts/check_version.sh (CI,
# Module Code-Owner Agent Review, and Release workflows).
# Strictly Bash 3.2 compatible.
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

FAILED=0
fail_guard() {
  echo "❌ [PR Guardrail] $*" >&2
  FAILED=1
}

echo "========================================================"
echo "🛡️ Verifying PR Docs, llms.txt, CodeGraph & Path Guardrails"
echo "========================================================"

# 1. Extract canonical release version from CHANGELOG.md
SEMVER_PATTERN='[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?'
EXPECTED_VER="$(sed -n -E "s/^## \[(${SEMVER_PATTERN})\].*/\1/p" CHANGELOG.md | head -n1)"
if [ -z "${EXPECTED_VER}" ]; then
  fail_guard "Could not determine release version from CHANGELOG.md"
  exit 1
fi
echo "   - Canonical version: v${EXPECTED_VER}"

# 2. Byte-for-byte llms.txt <-> docs/llms.txt parity
if [ ! -s "llms.txt" ] || [ ! -s "docs/llms.txt" ]; then
  fail_guard "Both llms.txt and docs/llms.txt must exist and be non-empty"
elif ! cmp -s "llms.txt" "docs/llms.txt"; then
  fail_guard "llms.txt and docs/llms.txt have drifted! Keep them byte-for-byte identical."
else
  echo "   - llms.txt <-> docs/llms.txt parity: identical ✅"
fi

# 3. Zero machine-specific / hardcoded local paths across all tracked files
LOCAL_PATH_REGEX='(/Users/[A-Za-z0-9._-]+/|/home/[A-Za-z0-9._-]+/|C:[\\/]Users[\\/]|~/Documents|~/Downloads)'
LOCAL_PATH_HITS=""
while IFS= read -r tracked_file; do
  [ -f "${tracked_file}" ] || continue
  case "${tracked_file}" in
    scripts/check_version.sh|scripts/check_docs_guardrails.sh|*.png|*.jpg|*.jpeg|*.gif|*.ico|*.woff2|*.pdf|*.zip|*.tar.gz)
      continue
      ;;
  esac
  file_hits="$(grep -nE "${LOCAL_PATH_REGEX}" "${tracked_file}" 2>/dev/null || true)"
  if [ -n "${file_hits}" ]; then
    LOCAL_PATH_HITS="${LOCAL_PATH_HITS}${tracked_file}:
${file_hits}
"
  fi
done < <(git ls-files)

if [ -n "${LOCAL_PATH_HITS}" ]; then
  fail_guard "Hardcoded local/machine-specific path(s) detected in tracked files:"
  printf '%b' "${LOCAL_PATH_HITS}" >&2
else
  echo "   - Local-path-agnostic hygiene (all tracked files): 0 violations ✅"
fi

# 4. Docs portal grounding links check (docs/index.html)
if [ -s "docs/index.html" ]; then
  for link_ref in "AGENTS.md" "FLOWS.md" "CODEGRAPH.md" "llms.txt"; do
    if ! grep -Fq "${link_ref}" docs/index.html; then
      fail_guard "docs/index.html is missing grounding reference '${link_ref}'"
    fi
  done
  echo "   - docs/index.html grounding references: verified ✅"
else
  fail_guard "docs/index.html is missing or empty"
fi

# 5. Mandatory 6-step grounding artifacts & version parity across all canonical docs
REQUIRED_DOCS=(
  "AGENTS.md"
  "README.md"
  "CONTRIBUTING.md"
  "SECURITY.md"
  "TESTING_PARAMETERS.md"
  "docs/ARCHITECTURE.md"
  "docs/FLOWS.md"
  "docs/CODEGRAPH.md"
  "docs/VERSIONING.md"
  "docs/index.html"
  "llms.txt"
  "docs/llms.txt"
  "skills/go-libs/SKILL.md"
)
for doc in "${REQUIRED_DOCS[@]}"; do
  if [ ! -s "${doc}" ]; then
    fail_guard "Required grounding/doc file missing or empty: ${doc}"
  fi
done

VERSION_SYNC_FILES=(
  "README.md"
  "AGENTS.md"
  "llms.txt"
  "docs/llms.txt"
  "docs/index.html"
  "docs/CODEGRAPH.md"
  "docs/FLOWS.md"
  "docs/VERSIONING.md"
  "skills/go-libs/SKILL.md"
)
for vf in "${VERSION_SYNC_FILES[@]}"; do
  if [ -f "${vf}" ] && ! grep -Fq "${EXPECTED_VER}" "${vf}"; then
    fail_guard "${vf} does not reference current release version ${EXPECTED_VER}"
  fi
done
echo "   - Release version v${EXPECTED_VER} parity across canonical docs & umbrella skill: verified ✅"

# 6. Live package count parity & CodeGraph completeness
PKG_LIST="$(go list ./... | grep -vE '^github\.com/abeta-dev/go-libs$|/(loadgen|tests?)$' | sed 's|^github\.com/abeta-dev/go-libs/||' | sort)"
PKG_COUNT="$(printf '%s\n' "${PKG_LIST}" | wc -l | tr -d ' ')"

COUNT_FILES=(
  "README.md"
  "AGENTS.md"
  "CONTRIBUTING.md"
  "docs/ARCHITECTURE.md"
  "docs/index.html"
  "llms.txt"
  "docs/llms.txt"
  "skills/go-libs/SKILL.md"
  ".github/module-agents.json"
  ".github/PULL_REQUEST_TEMPLATE.md"
)
for cf in "${COUNT_FILES[@]}"; do
  if [ -f "${cf}" ] && ! grep -Eq "\b${PKG_COUNT}\b" "${cf}"; then
    fail_guard "${cf} does not match measured package count (${PKG_COUNT})"
  fi
done

MISSING_CG=""
while IFS= read -r pkg; do
  [ -z "${pkg}" ] && continue
  if ! grep -Fq "\`${pkg}\`" docs/CODEGRAPH.md; then
    MISSING_CG="${MISSING_CG} ${pkg}"
  fi
done <<< "${PKG_LIST}"

if [ -n "${MISSING_CG}" ]; then
  fail_guard "docs/CODEGRAPH.md is missing package(s):${MISSING_CG}"
else
  echo "   - Live package count (${PKG_COUNT}) & docs/CODEGRAPH.md coverage: verified ✅"
fi


# 7. SECURITY.md active minor-series parity (prevents stale supported-version tables)
EXPECTED_MINOR="${EXPECTED_VER%.*}"
if [ -s "SECURITY.md" ]; then
  if ! grep -Eq "${EXPECTED_MINOR}\.x.*Active / Current|Active / Current.*${EXPECTED_MINOR}\.x" SECURITY.md; then
    fail_guard "SECURITY.md must mark ${EXPECTED_MINOR}.x as Active / Current"
  fi
  STALE_SEC_ACTIVE="$(grep -En 'Active / Current' SECURITY.md | grep -Ev "${EXPECTED_MINOR}\.x" || true)"
  if [ -n "${STALE_SEC_ACTIVE}" ]; then
    fail_guard "SECURITY.md marks an outdated series as Active / Current: ${STALE_SEC_ACTIVE}"
  fi
  STALE_SEC_CUR="$(grep -Eo '\(currently v[0-9]+\.[0-9]+\.[0-9]+\)' SECURITY.md | grep -Fv "(currently v${EXPECTED_VER})" || true)"
  if [ -n "${STALE_SEC_CUR}" ]; then
    fail_guard "SECURITY.md has stale current-release text: ${STALE_SEC_CUR}"
  fi
  echo "   - SECURITY.md active series (${EXPECTED_MINOR}.x) parity: verified ✅"
fi

# 8. Single-version companion consistency across canonical docs and portal
COMPANION_CONFLICTS="$(awk '
FNR == 1 { cur_repo = ""; cur_line = -100; max_dist = (FILENAME ~ /\.html$/) ? 15 : 0 }
{
  line = $0
  lower = tolower(line)
  if (lower ~ /<\/section>/) { cur_repo = ""; cur_line = -100; next }
  if (lower ~ /deprecated|since v0\.|remove in|discontinued|v0\.3\.0|v0\.2\.|v0\.4\.1|pre-migration|historical/) next
  rest = line
  while (length(rest) > 0) {
    best_pos = 0
    best_len = 0
    best_kind = ""
    best_val = ""
    p = index(rest, "go-fintech-india")
    if (p > 0 && (best_pos == 0 || p < best_pos)) { best_pos = p; best_len = 16; best_kind = "repo"; best_val = "go-fintech-india" }
    p = index(rest, "cloud-native-observability")
    if (p > 0 && (best_pos == 0 || p < best_pos)) { best_pos = p; best_len = 26; best_kind = "repo"; best_val = "cloud-native-observability" }
    p = index(rest, "go-app-kit")
    if (p > 0 && (best_pos == 0 || p < best_pos)) { best_pos = p; best_len = 10; best_kind = "repo"; best_val = "go-app-kit" }
    p = index(rest, "go-libs")
    if (p > 0 && (best_pos == 0 || p < best_pos)) { best_pos = p; best_len = 7; best_kind = "repo"; best_val = "go-libs" }
    if (match(rest, /v0\.[0-9]+\.[0-9]+/)) {
      if (best_pos == 0 || RSTART < best_pos) {
        best_pos = RSTART; best_len = RLENGTH; best_kind = "ver"; best_val = substr(rest, RSTART, RLENGTH)
      }
    }
    if (best_pos == 0) break
    if (best_kind == "repo") {
      cur_repo = best_val
      cur_line = FNR
    } else if (best_kind == "ver" && cur_repo != "" && (FNR - cur_line) <= max_dist) {
      k = cur_repo ":" best_val
      if (!(k in seen)) {
        seen[k] = FILENAME ":" FNR
        if (cur_repo in versions) {
          versions[cur_repo] = versions[cur_repo] ", " best_val " (" FILENAME ":" FNR ")"
          counts[cur_repo]++
        } else {
          versions[cur_repo] = best_val " (" FILENAME ":" FNR ")"
          counts[cur_repo] = 1
        }
      }
    }
    rest = substr(rest, best_pos + best_len)
  }
}
END {
  for (r in counts) {
    if (counts[r] > 1) {
      printf "%s has conflicting versions: %s\n", r, versions[r]
    }
  }
}
' docs/index.html README.md AGENTS.md llms.txt docs/llms.txt)"
if [ -n "${COMPANION_CONFLICTS}" ]; then
  fail_guard "Split-brain companion version drift detected:
${COMPANION_CONFLICTS}"
else
  echo "   - Single-version companion consistency (portal + canonical docs): verified ✅"
fi

# 9. Active // Deprecated: Since vX.Y.Z documentation synchronization
LIVE_DEP_VERS="$(git grep -hE '^[[:space:]]*//[[:space:]]*Deprecated: Since v[0-9]+\.[0-9]+\.[0-9]+' -- '*.go' ':!*_test.go' 2>/dev/null | sed -n -E 's/.*Since (v[0-9]+\.[0-9]+\.[0-9]+).*/\1/p' | sort -u || true)"
if [ -n "${LIVE_DEP_VERS}" ]; then
  DOC_DEP_HITS="$(grep -rnEi 'deprecated[[:space:]]+since[[:space:]]+`?v[0-9]+\.[0-9]+\.[0-9]+`?' README.md AGENTS.md docs/ARCHITECTURE.md docs/VERSIONING.md llms.txt docs/llms.txt docs/index.html skills/ 2>/dev/null || true)"
  if [ -n "${DOC_DEP_HITS}" ]; then
    while IFS= read -r dline; do
      [ -z "${dline}" ] && continue
      cited_ver="$(printf '%s\n' "${dline}" | sed -n -E 's/.*[Dd]eprecated[[:space:]]+[Ss]ince[[:space:]]+`?(v[0-9]+\.[0-9]+\.[0-9]+)`?.*/\1/p')"
      [ -z "${cited_ver}" ] && continue
      if ! printf '%s\n' "${LIVE_DEP_VERS}" | grep -Fxq "${cited_ver}"; then
        fail_guard "Documentation cites 'deprecated since ${cited_ver}' which does not match live Go source annotations (${LIVE_DEP_VERS}): ${dline}"
      fi
    done <<< "${DOC_DEP_HITS}"
  fi
  echo "   - Active deprecation 'Since vX.Y.Z' doc synchronization: verified ✅"
fi

# 10. TESTING_PARAMETERS.md current release & package-count parity
if [ -s "TESTING_PARAMETERS.md" ]; then
  if ! grep -Eq "v${EXPECTED_VER}.*\(Current\)" TESTING_PARAMETERS.md; then
    fail_guard "TESTING_PARAMETERS.md must mark v${EXPECTED_VER} as (Current)"
  fi
  STALE_TP_CUR="$(grep -En '\(Current\)' TESTING_PARAMETERS.md | grep -Fv "v${EXPECTED_VER}" || true)"
  if [ -n "${STALE_TP_CUR}" ]; then
    fail_guard "TESTING_PARAMETERS.md marks an older version as (Current): ${STALE_TP_CUR}"
  fi
  if ! grep -En '\(Current\)' TESTING_PARAMETERS.md | grep -Eq "\b${PKG_COUNT}\b"; then
    fail_guard "TESTING_PARAMETERS.md (Current) row must match measured package count (${PKG_COUNT})"
  fi
  echo "   - TESTING_PARAMETERS.md v${EXPECTED_VER} (${PKG_COUNT} pkgs) parity: verified ✅"
fi

# 11. Nightly stress matrix coverage for core concurrent/streaming/embedded packages
if [ -s ".github/workflows/nightly.yml" ]; then
  MISSING_NIGHTLY=""
  for npkg in circuitbreaker ratelimit workerpool cache idempotency shutdown retry sse sqlite etag loopbackguard compress tenantguard hmacauth deltasync reverseproxy fieldcrypto urlguard markdownutil configlayer; do
    if ! grep -Fq "./${npkg}/..." .github/workflows/nightly.yml; then
      MISSING_NIGHTLY="${MISSING_NIGHTLY} ${npkg}"
    fi
  done
  if [ -n "${MISSING_NIGHTLY}" ]; then
    fail_guard ".github/workflows/nightly.yml is missing stress-test coverage for:${MISSING_NIGHTLY}"
  else
    echo "   - Nightly race stress matrix (20 concurrent/streaming/security/embedded pkgs): verified ✅"
  fi
fi

echo "========================================================"
if [ "${FAILED}" -ne 0 ]; then
  echo "❌ PR documentation, llms.txt, CodeGraph & path guardrails failed!" >&2
  exit 1
fi
echo "✅ All PR documentation, llms.txt, CodeGraph & path-agnostic guardrails passed!"
echo "========================================================"

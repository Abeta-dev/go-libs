---
applyTo: ".github/workflows/**"
---

# GitHub Actions Supply-Chain & Fork-Safety Rules (`go-libs`)

1. **SHA-Pinned Actions Only**:
   - Pin every `uses:` action to a full 40-character commit SHA with a trailing version comment (e.g., `actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1`). Enforced by `./scripts/module_agent_review.sh` and OpenSSF Scorecard.
2. **Mandatory Node 24 Opt-In**:
   - Every workflow in `.github/workflows/*.yml` MUST set `FORCE_JAVASCRIPT_ACTIONS_TO_NODE24: true` in top-level `env:`. Enforced by `./scripts/module_agent_review.sh`.
3. **Least-Privilege Permissions & Credential Hygiene**:
   - Set restrictive top-level `permissions:` (`contents: read`) and elevate only on specific jobs that require write scopes (`pull-requests: write`, `issues: write`, `security-events: write`).
   - Pass `persist-credentials: false` on `actions/checkout` unless the job explicitly pushes commits or tags.
4. **Script-Injection & CVE-2026-54316 Hardening**:
   - NEVER interpolate `${{ github.event.* }}`, `${{ github.head_ref }}`, or any untrusted expression directly inside a `run:` script.
   - ALWAYS pass dynamic values through step `env:` variables and quote them safely in shell (`"${VAR}"`) or read them via `os.environ` in Python.
   - Validate numeric IDs (`^[0-9]+$`) and actor logins before interpolating them into `gh api` paths.
5. **Fork-PR Isolation**:
   - Privileged workflows triggered by `issue_comment` or `pull_request_target` MUST NEVER check out untrusted PR/fork head refs. Check out trusted `main` only (or omit checkout entirely) and read PR metadata/diffs exclusively via read-only GitHub API calls.
   - Double-verify maintainer permissions (`admin` or `write`) via `gh api "repos/${GITHUB_REPOSITORY}/collaborators/${ACTOR}/permission"` before executing comment-triggered actions.
   - Wrap untrusted PR titles, bodies, and diffs in explicit XML delimiters (`<UNTRUSTED_PR_DATA>...</UNTRUSTED_PR_DATA>`) with case-insensitive delimiter escaping (`</\s*UNTRUSTED_PR_DATA\s*>`) when sending content to LLMs, and never allow AI workflows to approve or merge PRs.
6. **YAML & Concurrency Hygiene**:
   - Follow `.yamllint` rules (2-space indentation, no trailing spaces, no duplicate keys, max 250-char lines) and verify every workflow parses with `yaml.safe_load`.
   - Use `concurrency:` groups on PR/comment/issue workflows to prevent duplicate runs.

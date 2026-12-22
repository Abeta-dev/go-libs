# GitHub Copilot Instructions — `go-libs` (`github.com/abeta-dev/go-libs`)

`go-libs` is a single-module Go Bill of Materials (`v0.18.0`, `Go 1.26.0`, **65 focused packages**, **1618 exported AST symbols**, **100.0% statement coverage**, zero business domain logic) plus an opt-in standalone `telemetry/otlp` submodule (`telemetry/otlp/go.mod`).

## Mandatory 6-Step Grounding Order

Before generating, modifying, or reviewing any file in this repository, read in this exact order:

1. **`AGENTS.md`** — Domain subskills, 5 Module Code-Owner Agents, leaf-import boundaries, and verification gates.
2. **`docs/ARCHITECTURE.md`** (and `docs/adr/`) — 4-tier dependency hierarchy and DAG layering rules.
3. **`docs/FLOWS.md`** — Inbound HTTP/Gin/stdlib `httpmw` pipeline order (CORS, timeouts, tenantguard, SLI metrics), caching/singleflight, SSE relay/`Hub` & precompressed delivery, loopback CSRF, outbound SSRF `urlguard`, AEAD/HKDF field encryption (`cryptoutil`, `fieldcrypto`), HMAC auth, delta-sync, layered config (`configlayer`), safe Markdown (`markdownutil`), reverse proxy, outbound `httpclient` resilience, and DB/SQLite lifecycles.
4. **`docs/CODEGRAPH.md`** (and narrowest matching `skills/<domain>/SKILL.md`) — AST dependency DAG, `1618` exported `file:line` symbol coordinates, and idiomatic domain patterns.
5. **`llms.txt`** — Complete 65-package catalog, exported API summary, and ecosystem references.
6. **Target Source Files** — Read raw `.go` / `.yml` / `.md` files only to verify exact signatures, edge cases, and tests before editing.

## Non-Negotiable Engineering Invariants

- **Go Toolchain**: `Go 1.26.0` (`go.mod`). Keep `gofmt` clean and pass `golangci-lint run ./...` (`.golangci.yml`, `gocyclo <= 15`).
- **Zero Business Logic & Leaf-Import Isolation**: Run `./scripts/check_leaf_imports.sh`. All **52 Depth-0 pure internal leaf packages** must have zero internal `github.com/abeta-dev/go-libs/*` production imports, and all **59 minimal-footprint leaf packages** must remain free of `gin`, `pgx`, and `opentelemetry`.
- **100.0% Statement Coverage & Zero Races**: Run `./scripts/check_coverage.sh` and `go test -race ./...`. Every package must remain at **100.0%** statement coverage with zero drift against `README.md` and `.github/badges/coverage.json`.
- **Strict `N + 2` Deprecation Policy**: Run `./scripts/check_deprecation.sh`. Every deprecation comment must follow `// Deprecated: Since vX.Y.Z (remove in >= vA.B.C). Use <Replacement> instead.` with at least a 2-minor-release window (`N + 2`).
- **Docs, `llms.txt` & Portal Hygiene**: Run `./scripts/check_docs_guardrails.sh` and `./scripts/check_version.sh`. Keep `llms.txt` and `docs/llms.txt` **byte-for-byte identical**, keep `docs/index.html` at **0 findings** with `impeccable detect --json docs/index.html` (`[]`), and never commit machine-specific absolute filesystem paths or secrets (`./scripts/check_secrets.sh`).
- **Workflow Supply-Chain Security**: Pin every third-party GitHub Action to a 40-char commit SHA, set `FORCE_JAVASCRIPT_ACTIONS_TO_NODE24: true`, enforce least-privilege `permissions:`, and never interpolate `${{ github.event.* }}` or `${{ github.head_ref }}` inside `run:` blocks.

## Custom Agents & Scoped Instructions

- **Custom Agents (`.github/agents/`)**:
  - `pr-reviewer` (`.github/agents/pr-reviewer.agent.md`) — Read-only architectural, correctness, concurrency, coverage, and docs-parity PR reviewer (also drives fork-safe `/ai-review`).
  - `security-auditor` (`.github/agents/security-auditor.agent.md`) — Read-only Go security, crypto/auth/SSRF/CSRF/PII, and GitHub Actions supply-chain auditor.
  - `docs-sync` (`.github/agents/docs-sync.agent.md`) — Synchronizes canonical docs, `llms.txt` ↔ `docs/llms.txt`, `docs/CODEGRAPH.md`, `skills/*/SKILL.md`, and `docs/index.html`.
  - `go-module-engineer` (`.github/agents/go-module-engineer.agent.md`) — Implements and tests Go 1.26.0 packages with 100.0% coverage, `-race` cleanliness, and leaf-import isolation.
- **Scoped Path Rules (`.github/instructions/`)**: `go.instructions.md`, `docs.instructions.md`, and `workflows.instructions.md`.
- **Local Verification Gate**: Always run `./scripts/module_agent_review.sh --base origin/main --head HEAD` alongside the `./scripts/check_*.sh` suite before opening or updating a PR.

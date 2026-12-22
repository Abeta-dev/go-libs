# AGENTS.md — `go-libs` (`github.com/abeta-dev/go-libs`)

This repository provides **64 focused, production-hardened Go packages** (`v0.18.0`, `Go 1.26.0`, **100.0% statement coverage**) covering HTTP & Gin middleware (including full stdlib `httpmw` parity with `ginmw`, feature-flag gates, RFC 8693 impersonation safety guards, `LoopbackOnly`, `EdgeCache`, zero-`pgx` `Idempotency`, uniform `ErrorWriter` strategy & SLI quantiles), strict CORS/URL/RFC 6266 helpers & bounded JSON request decoding (`httputil.DecodeJSON`/`DecodeOptionalJSON`), request deadlines, canonical SLI metrics, outbound SSRF URL/dialer guard, allowlisted reverse proxy, SSE streaming/relay/pub-sub hub (oldest eviction, slow-consumer close, `PublishAll`, monotonic IDs), ETag/version-gated caching, loopback CSRF guards, deep upload verification (`fileguard`), OAuth2 CSRF/PKCE/sealed-AAD tokens & error classification (`oauthstate`), fail-closed JTI/subject revocation caching (`revocation`), anti-stampede proactive token refresh (`tokenmgr`), bounded async event batching (`batcher`), clamped TTL-cached runtime settings (`runtimesettings`), cryptographic prefixed public IDs (`idgen`), process build metadata (`buildinfo`), AES-256-GCM AEAD field encryption & HKDF keyrings + signed tokens (`cryptoutil`, `fieldcrypto`), HMAC-SHA256 request auth, generic LWW delta-sync, layered config resolution, deterministic feature flags (`featureflag`), RFC 8693 impersonation safety evaluation (`impersonation`), safe Markdown link sanitization, WGS84 geospatial/geofencing (`geoutil`), bounded CSV ingestion (`csvimport`), FSRS v4.5 spaced-repetition scheduling (`spacedrep`), resilience & concurrency, PostgreSQL (`db`, `idempotency/pgstore`) & embedded SQLite WAL helpers, observability, security & RBAC, and foundational type-safe utilities.

## Mandatory Grounding Before Generation (Fixed Analysis Order)

Before generating, modifying, or reviewing any code in this repository, **follow this exact 6-step analysis order**:

1. **`AGENTS.md`** *(this file)* — Identify the matching domain subskill, Module Code-Owner Agent, leaf-import boundaries, and verification gates.
2. **Architecture Docs** — Read [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) and [`docs/adr/`](docs/adr/) to verify 4-tier layering and DAG rules.
3. **Flow Docs** — Read [`docs/FLOWS.md`](docs/FLOWS.md) to trace middleware ordering, caching/singleflight, SSE/precompressed delivery, loopback CSRF, HTTP resilience, and DB/SQLite transaction lifecycles.
4. **Pattern Docs (Domain Subskills)** — Load the narrowest matching `skills/<domain>/SKILL.md` from the Skill Routing Table below (single source of truth for idiomatic patterns and option builders).
5. **CodeGraph & Symbol Index** — Consult [`docs/CODEGRAPH.md`](docs/CODEGRAPH.md) (AST dependency DAG and exported `file:line` symbol coordinates) and [`llms.txt`](llms.txt) — plus local `graphify-out/GRAPH_REPORT.md` / `graphify-out/graph.json` when available — to pinpoint exact packages and symbols.
6. **Source Reads Only for Verification** — Open raw `.go` files **only** to verify exact signatures, edge cases, and tests for the specific targets identified in Steps 1–5 before editing.

## Skill Routing Table

Load the smallest subskill that matches your task:

| Skill | Path | When to Load |
| :--- | :--- | :--- |
| **`go-libs` (Umbrella)** | [`skills/go-libs/SKILL.md`](skills/go-libs/SKILL.md) | Choosing among the 64 packages, cross-package wiring, or running repository truth gates. |
| **`go-libs-resilience`** | [`skills/go-libs-resilience/SKILL.md`](skills/go-libs-resilience/SKILL.md) | `retry`, `batcher` (bounded async O(1) ring batcher), `circuitbreaker`, `ratelimit` (`RealIPStrict`, `StrictRealIPOptions`, `RealIPWithOptions`, `WithTrustedPlatformHeader`, `WithMaxKeys`, `AllowRemaining`, `NewWithLimiterOptions`), `workerpool`, `cache` (prefix/tag invalidation + `FetchStatus`), `async`, `shutdown`, `fsm`, `clock`, `metrics`, `tokenmgr` (per-key CAS proactive token refresh manager). |
| **`go-libs-http-gin`** | [`skills/go-libs-http-gin/SKILL.md`](skills/go-libs-http-gin/SKILL.md) | `ginmw` (`CORSWithConfig`, `Timeout`, `EdgeCache`, membership-enforced `RequireTenant`, `RequireFeature`, `ImpersonationGuard` with `OnDeniedWriter`, SLI `REDMetrics` + `Snapshot`/`Quantile`/`WithRuntimeMetrics`/`WithSkipFunc`/`WithMetricsRouteResolver`, filtered `Logger`, `WithRecoveryErrorWriter`), `httpmw` (full `ginmw` parity: canonical SLI `MetricsTracker`/`REDMetrics`/`MetricsEndpoint`, membership-enforced `RequireTenant` unified on `tenantguard`, filtered/route-redacted `Logger`, `LoopbackOnly`, `EdgeCache`, zero-`pgx` `Idempotency`, `Timeout`, `RequireFeature`, `ImpersonationGuard`, uniform `ErrorWriter` strategy), `compress` (`New`/`WithSkipFunc`, `PrecompressedFileServer` + SSE/WebSocket-safe compression), `etag`, `loopbackguard` (`IsLoopbackRemoteAddr`, strict Referer, fallback headers, cookie, auto native bypass), `reverseproxy`, `sse` (`RelayStream` + sharded `Hub` with `WithMaxSilentPerKey`, `WithEvictOldest`, `WithMaxForKey`, `WithSilentMaxForKey`, `WithSlowConsumerPolicy`, `PublishToKeys`, `PublishAll`, `WithMonotonicEventIDs`, `WithEventIDPrefix`), `tenantguard` (`MembershipResolver`, `Principal`, cross-tenant IDOR guard), `urlguard` (SSRF-safe URL validator, single-label host defense, redirect header stripping, `SafeDialFunc`, `ResolveAndValidateIPs`), `httpclient` (`DefaultTransport`, `NewInstrumented`, `WithIdempotentRetryOnly`, `429`/`Retry-After`, `WithOnAttempt`), `httputil` (bounded `DecodeJSON`/`DecodeOptionalJSON`, strict real-preflight `CORS` with `MaxAge` & `MergeVaryHeaders`, `ValidateSafeURL`, `SanitizeFilename`, `FormatContentDisposition`), `pagination`, `idempotency` (`WithKeyScope`, `WithMaxResponseBytes`) & `idempotency/pgstore`, `health` (`WithBuildInfo`, `WithMetadata`, `WithTimeout`, `WithRedactErrors`, zero-body `HEAD`, lock-free `runtime/metrics`), `requestid`, `recovery` (`WithPanicHook`, `WithErrorWriter`, `WithDisableDefaultLog`), `securityheaders` (`WithDisableHSTS`, `WithHSTSOnlyOverHTTPS`, `WithFrameOptionsResolver`, `WithDisableFrameOptions`, `WithCOOP`, `WithDisableXSSProtection`, `WithCacheControl`, `WithCSPResolver`), `bodylimit`, `validation`. |
| **`go-libs-data-security`** | [`skills/go-libs-data-security/SKILL.md`](skills/go-libs-data-security/SKILL.md) | `db` (`pgxpool` + `WithTx`, `WithQuerier`, `TxBeginner`), `sqlite` (WAL, `BEGIN IMMEDIATE`, `user_version` migrations, `VACUUM INTO` backup), `rbac`, `rbaccontext`, `hmacauth`, `jwks`, `cryptoutil` (multi-KID AES-256-GCM `FieldCipher`, `Keyring`, `DeriveKeyHKDF`, HMAC-SHA256 hex & Base64, `SignedTokenCodec`, bcrypt), `fieldcrypto` (zero-dep HKDF AES-256-GCM encryption + blind index + wire-compat encoding/KDF/normalizer/independent empty-passthrough options + legacy fallback), `fileguard` (deep magic-byte, active-content, zip-bomb, ZipSlip & macro upload verifier), `oauthstate` (CSRF state, RFC 7636 PKCE, AES-256-GCM AAD sealed tokens & OAuth error classifier), `revocation` (fail-closed positive+negative LRU JTI/subject revocation checker), `telemetry` (`WithTracerProvider`, `TraceAndSpanID`), `logger` (`WithValueScrubber`, zero-OTel `NewTraceContextHandler`). |
| **`go-libs-foundation`** | [`skills/go-libs-foundation/SKILL.md`](skills/go-libs-foundation/SKILL.md) | `apperror`, `buildinfo` (`Current`, `Merge`, `Map`, `AnyMap`), `configlayer` (typed layered config merge policies & hard clamping), `csvimport` (bounded CSV ingestion, BOM/header normalization, alias mapping, `WithLazyQuotes`, `WithTruncateOnRowLimit`), `deltasync`, `env` (`Float64`, `Slice`, `LoadDotEnv`, `LoadDotEnvOverload`), `featureflag` (deterministic SHA-256 rollout bucketing, TTL-cached registry & tenant overrides), `geoutil` (WGS84 Haversine, bearing, circular/polygonal geofencing, ETA), `idgen` (cryptographic prefixed public IDs with Base62/Base32/Base64URL/Hex strategies), `impersonation` (RFC 8693 actor-subject safety guard, fail-closed path normalization & read-only default evaluation), `markdownutil` (`O(n)` safe Markdown link sanitization & extraction), `piimask` (DPDP/GDPR masking, salted IP digest, `ScrubOTPsAndSecrets`, `ScrubText`/`ScrubTextWithOptions` with `WithPlaceholder`/`WithRedactContactLinks`, `ScrubMap`), `runtimesettings` (TTL-cached singleflight clamped typed settings store), `sliceutil`, `spacedrep` (FSRS v4.5 spaced-repetition scheduler), `maputil`, `stringutil` (`PrefixedID`, `FirstNonEmpty`, `NullIfBlank`), `timeutil` (`DateOnly`, `ParseISODate`, `CalendarDaysBetween`, `FiscalYearRange`), `uuidutil` (`NewV7`, `NewV7String`). |

## Module Code-Owner Agents & Automated PR Review

Every file and package in `go-libs` is governed by one of **5 Module Code-Owner Agents** defined in [`.github/CODEOWNERS`](.github/CODEOWNERS) and [`.github/module-agents.json`](.github/module-agents.json), and enforced automatically on every PR via [`.github/workflows/module-agent-review.yml`](.github/workflows/module-agent-review.yml) and [`./scripts/module_agent_review.sh`](scripts/module_agent_review.sh):

| Module Code-Owner Agent | Companion Skill | Owned Modules / Scope |
| :--- | :--- | :--- |
| **`@go-libs-foundation-agent`** | [`skills/go-libs-foundation/SKILL.md`](skills/go-libs-foundation/SKILL.md) | `/apperror/`, `/buildinfo/`, `/configlayer/`, `/csvimport/`, `/deltasync/`, `/env/`, `/featureflag/`, `/geoutil/`, `/idgen/`, `/impersonation/`, `/markdownutil/`, `/piimask/`, `/runtimesettings/`, `/sliceutil/`, `/spacedrep/`, `/maputil/`, `/stringutil/`, `/timeutil/`, `/uuidutil/` |
| **`@go-libs-resilience-agent`** | [`skills/go-libs-resilience/SKILL.md`](skills/go-libs-resilience/SKILL.md) | `/retry/`, `/batcher/`, `/circuitbreaker/`, `/ratelimit/`, `/workerpool/`, `/cache/`, `/async/`, `/shutdown/`, `/fsm/`, `/clock/`, `/metrics/`, `/tokenmgr/` |
| **`@go-libs-http-gin-agent`** | [`skills/go-libs-http-gin/SKILL.md`](skills/go-libs-http-gin/SKILL.md) | `/ginmw/`, `/httpmw/`, `/compress/`, `/etag/`, `/loopbackguard/`, `/reverseproxy/`, `/sse/`, `/tenantguard/`, `/urlguard/`, `/httpclient/`, `/httputil/`, `/pagination/`, `/idempotency/`, `/idempotency/pgstore/`, `/health/`, `/requestid/`, `/recovery/`, `/securityheaders/`, `/bodylimit/`, `/validation/` |
| **`@go-libs-data-security-agent`** | [`skills/go-libs-data-security/SKILL.md`](skills/go-libs-data-security/SKILL.md) | `/db/`, `/sqlite/`, `/rbac/`, `/rbaccontext/`, `/hmacauth/`, `/jwks/`, `/cryptoutil/`, `/fieldcrypto/`, `/fileguard/`, `/oauthstate/`, `/revocation/`, `/telemetry/`, `/logger/` |
| **`@go-libs-platform-governance-agent`** | [`skills/go-libs/SKILL.md`](skills/go-libs/SKILL.md) | `/.github/`, `/scripts/`, `/docs/`, `/skills/`, `/examples/`, `/deploy/`, `/benchmarks/`, `/AGENTS.md`, `/README.md`, `/CHANGELOG.md`, `/llms.txt`, `/go.mod`, `/go.sum` |

Run the Module Code-Owner Agent review locally against any branch or PR diff:

```bash
./scripts/module_agent_review.sh --base origin/main --head HEAD
```

## GitHub Agents, Copilot Instructions & Fork-Safe Automation

- **Repository & Scoped Copilot Instructions**: [`.github/copilot-instructions.md`](.github/copilot-instructions.md) plus path-scoped rules in [`.github/instructions/go.instructions.md`](.github/instructions/go.instructions.md), [`.github/instructions/docs.instructions.md`](.github/instructions/docs.instructions.md), and [`.github/instructions/workflows.instructions.md`](.github/instructions/workflows.instructions.md).
- **Custom Agents (`.github/agents/`)**: [`pr-reviewer`](.github/agents/pr-reviewer.agent.md) (read-only PR rubric), [`security-auditor`](.github/agents/security-auditor.agent.md) (read-only Go & Actions security audit), [`docs-sync`](.github/agents/docs-sync.agent.md) (docs/`llms.txt`/portal sync), and [`go-module-engineer`](.github/agents/go-module-engineer.agent.md) (Go 1.26.0 package engineering).
- **Copilot Environment Setup**: [`.github/workflows/copilot-setup-steps.yml`](.github/workflows/copilot-setup-steps.yml) pre-installs `Go 1.26.0`, `golangci-lint`, `govulncheck`, and SHA-256-verified `impeccable`.
- **Fork-Safe Maintainer `/ai-review`**: Comment `/ai-review` (or trigger `workflow_dispatch`) on any PR to run [`.github/workflows/ai-pr-review.yml`](.github/workflows/ai-pr-review.yml), which verifies collaborator `admin`/`write` permission, checks out trusted `main` only, inspects PR diffs read-only (capped at 24 KiB) inside `<UNTRUSTED_PR_DATA>` delimiters, and posts advisory sticky feedback without ever approving or merging PRs.
- **Zero-Secret Deterministic Issue Triage**: [`.github/workflows/issue-triage.yml`](.github/workflows/issue-triage.yml) classifies newly opened non-bot issues, applies matching existing labels, and routes security reports to [`SECURITY.md`](SECURITY.md).

## Mandatory Verification Gates

Before committing or opening a PR in this repository, always run:

```bash
./scripts/check_secrets.sh
./scripts/check_version.sh
./scripts/check_docs_guardrails.sh
./scripts/check_leaf_imports.sh
./scripts/check_deprecation.sh
./scripts/check_coverage.sh
go test -race ./...
```

- **Secret Scanning Gate**: `scripts/check_secrets.sh` runs TruffleHog secret scanning across both git commit history and the working tree (also enforced in CI via the `secret-scan` job).
- **Package Count Gate**: `scripts/check_version.sh` enforces `EXPECTED_PKG_COUNT=64`. Adding or removing a top-level package requires updating `EXPECTED_PKG_COUNT` in `scripts/check_version.sh` and documenting the package in `README.md`.
- **Leaf Import & DAG Isolation Gate**: `scripts/check_leaf_imports.sh` verifies that all **51 Depth-0 pure internal leaf packages** have zero internal `github.com/abeta-dev/go-libs/*` production imports and all **58 minimal-footprint packages** remain free of `gin`, `pgx`, and `otel` dependencies in an isolated `go.mod` sandbox.
- **Strict `N + 2` Deprecation Window Gate**: `scripts/check_deprecation.sh` enforces `// Deprecated: Since vX.Y.Z (remove in >= vA.B.C). Use <Replacement> instead.` with at least a 2-minor-release (`N + 2`) deprecation window and blocks premature removal against previous release tags.
- **Coverage Gate**: `scripts/check_coverage.sh` enforces `100.0%` statement coverage across all 64 packages and zero drift against `README.md` and `.github/badges/coverage.json`.
- **PR Docs, `llms.txt`, CodeGraph & Path-Agnostic Guardrails (`./scripts/check_docs_guardrails.sh`)**: Automatically invoked by `check_version.sh` on every PR to enforce byte-for-byte `llms.txt` ↔ `docs/llms.txt` parity, `vX.Y.Z` lock-step across all canonical docs/skills/portal, live 64-package inventory & `docs/CODEGRAPH.md` completeness, and zero hardcoded local or home-directory paths across all tracked files.
- **Version Parity Gate**: All `@v` version references in `README.md`, `CONTRIBUTING.md`, and `docs/**/*.md` must match the latest release tag (`@v0.18.0`).
- **Toolchain Gate**: Requires `Go 1.26.0` (`go.mod` directive `go 1.26.0`).
- **Mandatory End-to-End PR Protocol (Every PR)**: For every PR, run full code/security review + `golangci-lint run ./...`, run `/impeccable` (`impeccable detect --json docs/index.html` = `[]`) on `docs/index.html`, synchronize all relative `.md` docs, `llms.txt` / `docs/llms.txt`, `docs/CODEGRAPH.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `skills/*/SKILL.md`, and bump `vX.Y.Z` when shipping new features/fixes/dependency updates; after merge, cut/verify the GitHub Release & Go proxy (when bumped), sync companion repos & GitHub repo About metadata, and rebuild local `graphify-out/` knowledge graphs cleanly with zero local-path leaks.

### Ruthless PR Review & Go 1.26 Addon Skills

- **Core Ruthless PR Review Harness**: [`skills/abeta-ruthless-pr-review/SKILL.md`](skills/abeta-ruthless-pr-review/SKILL.md) — zero-leniency self-PR & external-PR audit across Architecture/Flow, SOLID, DRY, Cohesion, Footprint, Performance, Security, and Truth Gates.
- **Go 1.26 Stack Addon**: [`skills/abeta-review-addon-go/SKILL.md`](skills/abeta-review-addon-go/SKILL.md) — zero-alloc hot paths, context-cancelable locks, Depth-0 leaf isolation, `omitzero`, `100.0%` coverage, and strict `.golangci.yml` enforcement.

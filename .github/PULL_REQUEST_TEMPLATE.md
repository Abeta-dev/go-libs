## Summary
<!-- Provide a concise summary of the architectural problem solved and the changes introduced by this PR. -->

## Related Issue
<!-- Fixes #(issue) or Relates to #(issue) -->

## Type of Change
- [ ] `feat`: New package primitive or backward-compatible capability
- [ ] `fix`: Bug fix, concurrency/race fix, or security hardening
- [ ] `perf`: Zero-allocation or throughput optimization with benchmark evidence
- [ ] `docs` / `skills`: Documentation, `llms.txt`, `docs/index.html`, or `skills/*/SKILL.md` sync
- [ ] `ci` / `chore`: Build, dependency, or verification gate update

## Subsystem / Package(s) Affected
- [ ] **HTTP & Gin Middleware**: `ginmw` · `httpmw` · `bodylimit` · `cacheepoch` · `compress` · `etag` · `health` · `httpclient` · `httputil` · `idempotency` · `idempotency/pgstore` · `loopbackguard` · `pagination` · `recovery` · `requestid` · `reverseproxy` · `securityheaders` · `sse` · `tenantguard` · `urlguard` · `validation`
- [ ] **Resilience & Concurrency**: `async` · `batcher` · `budgetguard` · `cache` · `circuitbreaker` · `clock` · `fsm` · `metrics` · `ratelimit` · `retry` · `shutdown` · `tokenmgr` · `workerpool`
- [ ] **Data, Security & Observability**: `admintoken` · `cryptoutil` · `db` · `fieldcrypto` · `fileguard` · `forwardauth` · `hmacauth` · `jwks` · `logger` · `oauthstate` · `obsring` · `rbac` · `rbaccontext` · `revocation` · `sqlite` · `telemetry`
- [ ] **Foundational Utilities**: `apperror` · `buildinfo` · `configlayer` · `csvimport` · `deltasync` · `env` · `featureflag` · `geoutil` · `idgen` · `impersonation` · `maputil` · `markdownutil` · `phoneutil` · `piimask` · `runtimesettings` · `sliceutil` · `spacedrep` · `stringutil` · `timeutil` · `uuidutil`
- [ ] **Reference Service & Docs**: `examples/microservice` · `docs/` · `skills/` · `.github/workflows/`

## Mandatory Quality & Security Gates
- [ ] `./scripts/check_secrets.sh` passed with **0 leaked credentials or verified TruffleHog findings**.
- [ ] `./scripts/check_version.sh` passed (`vMAJOR.MINOR.PATCH` parity, 70-package BOM sync, `gofmt`, and AST-verified `CHANGELOG.md` symbols).
- [ ] `./scripts/check_leaf_imports.sh` passed (all 57 Depth-0 pure leaves and 64 minimal-footprint leaf packages remain isolated).
- [ ] `./scripts/check_coverage.sh` passed with **100.0% statement coverage** across all 70 packages and zero badge drift.
- [ ] `go test -race ./...` and `(cd examples/microservice && go test -race -cover ./...)` passed with **0 data races** and **100.0% coverage**.
- [ ] `golangci-lint run ./...` passed with **0 issues**.
- [ ] `./scripts/check_docs_guardrails.sh` passed (`llms.txt` ↔ `docs/llms.txt` byte parity, `docs/CODEGRAPH.md` completeness, 70-package count sync, and 0 hardcoded local paths).
- [ ] **Documentation & AI Context Sync**: Updated `README.md`, `CHANGELOG.md`, `docs/index.html`, `docs/llms.txt` (`llms.txt`), `docs/CODEGRAPH.md`, `docs/FLOWS.md`, `AGENTS.md`, and `skills/*/SKILL.md` where applicable.
- [ ] **Public API Contract**: Added Godoc comments and testable `Example*()` functions for all newly exported symbols.
- [ ] **`/impeccable` & Knowledge Graph Hygiene**: Verified `impeccable detect --json docs/index.html` returns `[]` (`0` anti-patterns), `SECURITY.md` + `TESTING_PARAMETERS.md` + `nightly.yml` are updated, version bump is applied when shipping features/fixes, and local `graphify-out/` knowledge graphs are rebuilt path-agnostically.

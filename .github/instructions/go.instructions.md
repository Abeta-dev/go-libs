---
applyTo: "**/*.go"
---

# Go Package Engineering Rules (`go-libs`)

1. **Ground First**: Read `AGENTS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/CODEGRAPH.md`, `llms.txt`, and the narrowest domain skill (`skills/go-libs-{foundation,resilience,http-gin,data-security}/SKILL.md`) before editing any `.go` file.
2. **Go 1.26.0 & Zero Business Logic**: Target `Go 1.26.0` (`go.mod`). Packages provide reusable infrastructure mechanisms only — never introduce business entities, tenant schemas, or application domain policies.
3. **4-Tier DAG & Leaf-Import Isolation**:
   - Imports must flow strictly downward across the 4-tier architecture (Layer 4 `ginmw`/`httpmw` → Layer 3 middleware/data → Layer 2 resilience primitives → Layer 1 foundation).
   - Never add internal `github.com/abeta-dev/go-libs/*` imports to any of the **40 Depth-0 pure internal leaf packages**.
   - Never pull `gin`, `pgx`, or `opentelemetry` into any of the **47 minimal-footprint leaf packages**. Verify with `./scripts/check_leaf_imports.sh`.
4. **Concurrency & Resource Safety**:
   - Never spawn unbounded `go func()` goroutines; use `workerpool.Pool`, `async.GoCtx`, or explicit context-bounded lifecycles with clean teardown.
   - Always close HTTP response bodies (`bodyclose`), propagate `context.Context` (`noctx`), and pass `go test -race ./...` cleanly.
5. **Security & Cryptography**:
   - Use constant-time comparisons (`crypto/subtle`) and authenticated AES-256-GCM AEAD + HKDF (`cryptoutil.FieldCipher`, `fieldcrypto.Keyring`) for encryption, blind indexing, tokens, signatures, and secrets.
   - Enforce fail-closed defaults on auth, RBAC, tenant membership (`tenantguard`, `ginmw.RequireTenant`), loopback/CSRF (`loopbackguard`), outbound SSRF (`urlguard`), strict CORS/URL/RFC 6266 helpers (`httputil`), allowlisted proxying (`reverseproxy`), request deadlines (`ginmw.Timeout`, `httpmw.Timeout`, `httpclient`), safe `O(n)` Markdown link sanitization (`markdownutil`), restrictive config clamping (`configlayer`), and body-size caps (`bodylimit`).
   - Scrub/mask sensitive PII, credentials, OTPs, bearer tokens, and maps before logging (`piimask.ScrubMap`, `logger.WithValueScrubber`).
6. **100.0% Statement Coverage & Linting**:
   - Maintain **100.0% statement coverage** across all 53 packages (`./scripts/check_coverage.sh`).
   - Keep `gofmt` clean and pass `golangci-lint run ./...` (`.golangci.yml`: `gocyclo <= 15`, `errorlint`, `gosec`, `gocritic`, `prealloc`, `revive`, `staticcheck`, `govet`).
   - Add Godoc comments and testable `Example*()` functions for all newly exported symbols.
7. **Strict `N + 2` Deprecation Policy**:
   - Never break or silently remove exported symbols. Annotate deprecations as:
     `// Deprecated: Since vX.Y.Z (remove in >= vA.B.C). Use <Replacement> instead.`
     where the removal minor version is at least `N + 2`, and verify with `./scripts/check_deprecation.sh`.

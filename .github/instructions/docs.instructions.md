---
applyTo: "{README.md,AGENTS.md,CHANGELOG.md,SECURITY.md,llms.txt,docs/**}"
---

# Documentation, `llms.txt` & Portal Synchronization Rules (`go-libs`)

1. **Byte-for-Byte `llms.txt` Parity**: `llms.txt` and `docs/llms.txt` MUST remain byte-for-byte identical (`cmp -s llms.txt docs/llms.txt`). Whenever editing one, immediately sync the other.
2. **Version & Package Count Lock-Step**:
   - Keep release version references (`vX.Y.Z` / `@vX.Y.Z`) synchronized across `README.md`, `AGENTS.md`, `CHANGELOG.md`, `CONTRIBUTING.md`, `SECURITY.md`, `TESTING_PARAMETERS.md`, `docs/ARCHITECTURE.md`, `docs/FLOWS.md`, `docs/CODEGRAPH.md`, `docs/VERSIONING.md`, `docs/index.html`, `llms.txt`, `docs/llms.txt`, and `skills/go-libs/SKILL.md`.
   - Do not bump the release version unless shipping Go runtime/library features, fixes, or dependency upgrades.
   - Keep package counts (`70` packages, `57` Depth-0 pure internal leaves, `64` minimal-footprint leaves), `docs/CODEGRAPH.md` entries (`1889` exported AST symbols), and `SECURITY.md` active minor series (`0.22.x`, currently `v0.22.0`, marked `Active / Current`) accurate.
   - Keep companion repository versions (`go-fintech-india`, `go-app-kit`, `cloud-native-observability`) consistent across `docs/index.html`, `README.md`, `AGENTS.md`, `llms.txt`, and `docs/llms.txt`.
3. **Zero Hardcoded Local Paths & Zero Secrets**:
   - Never commit machine-specific workstation paths, home-directory paths, or credentials in any tracked documentation or HTML file.
   - Never claim removed utility APIs (`TestDocumentationDoesNotClaimRemovedUtilityAPIs` in `docs_truth_test.go`) or stale Go toolchain versions below `Go 1.26.0`.
4. **Docs Portal `/impeccable` Quality Gate (`docs/index.html`)**:
   - Preserve semantic landmarks (`<main>`, `skip-link`, ARIA attributes), CSS custom property design tokens (`--*`), canonical lowercase `abeta-dev` links, and grounding references (`AGENTS.md`, `FLOWS.md`, `CODEGRAPH.md`, `llms.txt`).
   - Run `impeccable detect --json docs/index.html` and verify it returns `[]` (`0` anti-pattern findings).
5. **Mandatory Verification**:
   - Run `./scripts/check_docs_guardrails.sh`, `./scripts/check_version.sh`, `./scripts/check_secrets.sh`, and `go test -run TestDocumentation ./...`.

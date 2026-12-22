# `impersonation` Package

The `impersonation` package provides a zero-dependency RFC 8693 actor-subject impersonation safety guard with fail-closed path normalization, session expiration enforcement, sensitive path prefix blocking, and read-only default request evaluation.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **Fail-Closed Path Normalization (`NormalizePath`)**: Decodes percent-encoding, canonicalizes slashes and dot segments, and rejects traversal segments (`..`), backslashes, null bytes/control characters, invalid encodings, and double-encoded path separators with `ErrPathTraversal`.
- **Read-Only by Default (`Policy`, `DefaultPolicy`, `EffectiveMode`, `ModeReadOnly`, `ModeFull`, `Decision`)**: Empty modes default to `ModeReadOnly`, unknown modes fail with `ErrInvalidMode`, and `ModeFull` is downgraded to read-only unless `Policy.AllowFullMode` is explicitly enabled.
- **Always-Blocked Sensitive Prefixes, Suffixes & Matchers (`EvaluateRequest`)**: Blocks `/auth/password`, `/auth/mfa`, `/admin/impersonation`, and `/billing/payouts` (segment-boundary case-insensitive prefix match), plus configurable `Policy.BlockedPathSuffixes`, `Policy.BlockedPathMatcher`, and method-scoped `Policy.BlockedMethodPathMatcher`, even in `ModeFull`.
- **Read-Only POST Query & Exit Allowlist (`Policy.AllowedReadOnlyPostPaths`)**: Permits explicitly allowlisted read-only RPC/query or exit `POST` routes (exact paths or `{param}`/`:param`/`*` segment templates) during `ModeReadOnly` impersonation, strictly evaluated after traversal checks, `BlockedPathSuffixes`, `BlockedPathMatcher`, and `BlockedMethodPathMatcher`, while allowing strictly deeper allowlisted `POST` endpoints whose pattern literally names every segment of a matched `BlockedPathPrefixes` entry to operate without shadowing (never permitting wildcards to bypass blocked prefixes).
- **Context Propagation (`WithSession`, `SessionFromContext`)**: Carries RFC 8693 `Session` metadata (`SessionID`, `ActorID`, `ActorEmail`, `SubjectID`, `TenantID`, `Mode`, `Reason`, `ExpiresAt`) through standard `context.Context`.

## Usage

```go
package main

import (
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/impersonation"
)

func main() {
	now := time.Now().UTC()
	session := impersonation.Session{
		SessionID: "imp-1",
		ActorID:   "operator-7",
		SubjectID: "user-42",
		TenantID:  "tenant-a",
		Mode:      impersonation.ModeReadOnly,
		ExpiresAt: now.Add(15 * time.Minute),
	}

	decision := impersonation.EvaluateRequest("POST", "/api/v1/orders", session, impersonation.DefaultPolicy(), now)
	fmt.Printf("allowed=%t err=%v\n", decision.Allowed, decision.Err)
}
```

# `tenantguard` Package

The `tenantguard` package provides zero-dependency standard `net/http` middleware to prevent cross-tenant insecure direct object references (IDOR) by validating tenant membership before requests reach downstream handlers.

## Features

- **Fail-Closed Membership Check (`RequireTenant`, `Config`, `MembershipChecker`, `MembershipResolver`, `MembershipResolverFunc`, `Principal`)**: Verifies the `X-Tenant-ID` header (or custom `HeaderName`) against a caller-supplied `MembershipResolver`, context-injected `WithMembershipResolver` / `MembershipResolverFromContext`, or `MembershipChecker`, rejecting missing tenants with `400` and unauthorized callers or verifier errors with `403`.
- **Configurable Bypass (`AllowBypass`)**: Allows trusted cross-tenant or platform-admin requests to bypass membership enforcement while still propagating an optional tenant header when present.
- **Context Propagation (`WithTenantID`, `TenantIDFromContext`)**: Binds the verified tenant identifier into `context.Context` for downstream repositories and handlers.

## Usage

```go
package main

import (
	"context"
	"net/http"

	"github.com/abeta-dev/go-libs/tenantguard"
)

func main() {
	guard := tenantguard.RequireTenant(tenantguard.Config{
		ExtractUserID: func(r *http.Request) string {
			return r.Header.Get("X-User-ID")
		},
		Checker: func(ctx context.Context, userID, tenantID string) (bool, error) {
			return checkTenantMembership(ctx, userID, tenantID)
		},
	})

	handler := guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := tenantguard.TenantIDFromContext(r.Context())
		_, _ = w.Write([]byte("verified tenant: " + tenantID))
	}))

	_ = handler
}
```

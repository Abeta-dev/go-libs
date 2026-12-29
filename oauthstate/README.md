# `oauthstate` Package

The `oauthstate` package provides zero-dependency OAuth 2.0 and OIDC security primitives: CSPRNG CSRF state generation, RFC 7636 PKCE (`S256`) helpers, AES-256-GCM AAD-bound sealed tokens with TTL expiration, stateful single-use replay-proof `StateStore` / `SealedStore` persistence, secret-safe provider error redaction (`RedactError`), safe same-origin SPA callback redirect construction (`BuildSafeCallbackRedirect`), and permanent-vs-transient OAuth error classification.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **RFC 7636 PKCE & CSRF State (`PKCEPair`, `GeneratePKCE`, `GeneratePKCEFromReader`, `ComputePKCEChallenge`, `VerifyPKCE`, `GenerateState`, `GenerateStateFromReader`)**: Generates 43-character URL-safe verifiers and verifies `S256` challenges in constant time.
- **AES-256-GCM Sealed AAD Tokens (`Sealer`, `NewSealer`, `Seal`, `SealWithTTL`, `Open`, `WithTTL`, `WithNowFunc`, `WithRandReader`, `WithMaxClockSkew`)**: Encrypts JSON payloads with explicit Associated Authenticated Data (AAD), strict canonical base64url decoding, and TTL expiry validation (`ErrInvalidKey`, `ErrInvalidToken`, `ErrExpiredToken`, `ErrInvalidTTL`).
- **Stateful Single-Use `StateStore` & `SealedStore` (`StateStore`, `HashState`, `MemoryStateStore`, `NewMemoryStateStore`, `StoreOption`, `WithStoreClock`, `WithMaxEntries`, `WithRejectWhenFull`, `DefaultMaxStoreEntries`, `SealedStore`, `NewSealedStore`, `SealedStoreOption`, `WithStateBytes`, `WithStateRandReader`, `ErrStateNotFound`, `ErrStoreFull`, `ErrEmptyState`, `ErrNilSealer`, `ErrNilStore`)**: Combines server-side SHA-256 hashed single-use state persistence (atomic delete on `Consume`, lazy expiry pruning on write, bounded capacity) with AES-256-GCM AAD encryption so ciphertext never leaves the server and replayed or AAD-mismatched callbacks fail closed.
  - The login-start endpoint is unauthenticated, so anyone can create states. `MemoryStateStore` evicts the oldest pending state past `WithMaxEntries` (default `DefaultMaxStoreEntries`, 10,000), which means a flood of login starts can force real users to start again. Rate-limit that route per client with `ratelimit.New`, size `WithMaxEntries` above your peak of pending logins, or use a shared store.
- **Secret-Safe Error Redaction & Safe SPA Callback Redirect (`RedactError`, `BuildSafeCallbackRedirect`, `ErrInvalidCallbackURL`)**: Scrubs `client_secret`, `access_token`, `refresh_token`, `id_token`, `code`, `code_verifier`, `authorization`, Bearer tokens, and embedded URL credentials idempotently using precompiled regexes; constructs canonical same-origin callback redirects restricted to `https://` (or `http://localhost` / `http://127.0.0.1`) with clean relative paths that block `//`, `\`, traversal segments, scheme injection, double percent-encoding, and control characters.
- **OAuth Permanent vs. Transient Error Classifier (`ErrorClass`, `ErrorClassPermanent`, `ErrorClassTransient`, `ErrorClassUnknown`, `ClassifyOAuthError`, `IsPermanentOAuthError`)**: Distinguishes revoked/misconfigured grants (`invalid_grant`, `invalid_client`, `unauthorized_client`, `access_denied`, `401`/`403`) from retryable throttling/outages (`429`, `5xx`, `temporarily_unavailable`).

## Usage

```go
package main

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/abeta-dev/go-libs/oauthstate"
)

func main() {
	pair, _ := oauthstate.GeneratePKCE()
	key := make([]byte, oauthstate.KeySize)
	sealer, _ := oauthstate.NewSealer(key, oauthstate.WithTTL(10*time.Minute))
	store := oauthstate.NewMemoryStateStore(oauthstate.WithMaxEntries(10_000))
	sealedStore, _ := oauthstate.NewSealedStore(sealer, store)

	ctx := context.Background()
	aad := []byte("tenant:t1:provider:oidc")
	rawState, _ := sealedStore.Issue(ctx, map[string]string{"verifier": pair.Verifier}, aad, 10*time.Minute)

	var payload map[string]string
	_ = sealedStore.Consume(ctx, rawState, aad, &payload)

	redirectURL, _ := oauthstate.BuildSafeCallbackRedirect(
		"https://app.example.com",
		"/oauth/callback",
		url.Values{"status": {"connected"}},
	)
	fmt.Println(oauthstate.VerifyPKCE(payload["verifier"], pair.Challenge), redirectURL)
}
```

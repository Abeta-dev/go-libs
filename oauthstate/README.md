# `oauthstate` Package

The `oauthstate` package provides zero-dependency OAuth 2.0 and OIDC security primitives: CSPRNG CSRF state generation, RFC 7636 PKCE (`S256`) helpers, AES-256-GCM AAD-bound sealed tokens with TTL expiration, and permanent-vs-transient OAuth error classification.

## Features

- **Zero External & Internal Dependencies (Depth-0 Pure Leaf)**: Imports only Go standard library packages.
- **RFC 7636 PKCE & CSRF State (`PKCEPair`, `GeneratePKCE`, `GeneratePKCEFromReader`, `ComputePKCEChallenge`, `VerifyPKCE`, `GenerateState`, `GenerateStateFromReader`)**: Generates 43-character URL-safe verifiers and verifies `S256` challenges in constant time.
- **AES-256-GCM Sealed AAD Tokens (`Sealer`, `NewSealer`, `Seal`, `SealWithTTL`, `Open`, `WithTTL`, `WithNowFunc`, `WithRandReader`, `WithMaxClockSkew`)**: Encrypts JSON payloads with explicit Associated Authenticated Data (AAD), strict canonical base64url decoding, and TTL expiry validation (`ErrInvalidKey`, `ErrInvalidToken`, `ErrExpiredToken`, `ErrInvalidTTL`).
- **OAuth Permanent vs. Transient Error Classifier (`ErrorClass`, `ErrorClassPermanent`, `ErrorClassTransient`, `ErrorClassUnknown`, `ClassifyOAuthError`, `IsPermanentOAuthError`)**: Distinguishes revoked/misconfigured grants (`invalid_grant`, `invalid_client`, `unauthorized_client`, `access_denied`, `401`/`403`) from retryable throttling/outages (`429`, `5xx`, `temporarily_unavailable`).

## Usage

```go
package main

import (
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/oauthstate"
)

func main() {
	pair, _ := oauthstate.GeneratePKCE()
	key := make([]byte, oauthstate.KeySize)
	sealer, _ := oauthstate.NewSealer(key, oauthstate.WithTTL(10*time.Minute))

	token, _ := sealer.Seal(map[string]string{"verifier": pair.Verifier}, []byte("tenant:t1"))
	var payload map[string]string
	_ = sealer.Open(token, []byte("tenant:t1"), &payload)
	fmt.Println(oauthstate.VerifyPKCE(payload["verifier"], pair.Challenge))
}
```

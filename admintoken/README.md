# `admintoken`

Stateless HMAC-SHA256 bearer token codec for admin and impersonation sessions with zero-downtime key rotation, issuer/audience binding, strict clock-skew enforcement, and environment-safe password hash verification.

## Features

- **Depth-0 Internal Leaf**: Zero internal `github.com/abeta-dev/go-libs/*` imports and zero heavy framework dependencies (`gin`, `pgx`, `otel`).
- **Authenticated Token Codec (`Codec`, `NewCodec`)**:
  - Enforces `>= 32`-byte (`MinSecretLength`) non-whitespace signing secrets for both primary and rotated previous keys (`WithPreviousSecrets`).
  - Domain-separated HMAC-SHA256 wire format: `<prefix><base64url(JSON)>.<base64url(HMAC-SHA256)>` verified via constant-time `hmac.Equal` before JSON decoding.
  - Supports `Claims` (`JTI`, `Subject`, `Email`, `Roles`, `ActorID`, `Mode`, `Issuer`, `Audience`, `IssuedAt`, `ExpiresAt`), `WithClock`, `WithMaxClockSkew`, `WithIssuer`, `WithAudience`, `WithPrefix`, `WithDomain`, `WithDefaultTTL`, and `WithRandReader`.
  - Defensive secret cloning and zeroization via `(*Codec).Close()`.
- **Environment-Safe Password Hashes (`EncodeEnvHash`, `DecodeEnvHash`, `VerifyPassword`, `VerifyBcrypt`, `VerifyCredentialBcrypt`, `VerifySHA256Hex`)**:
  - Decodes both raw hashes (`$2a$12$...`) and `b64:<standard-or-raw-base64>` strings to avoid `$` variable interpolation bugs in Docker Compose, systemd, and Kubernetes manifests.
  - Constant-time identity + bcrypt verification (`VerifyCredentialBcrypt`) always executes bcrypt even on identity mismatch to mitigate account enumeration timing oracles.

## Quick Start

```go
codec, err := admintoken.NewCodec(
	primarySecret,
	admintoken.WithPreviousSecrets(previousSecret),
	admintoken.WithPrefix("adm."),
	admintoken.WithIssuer("control-plane"),
	admintoken.WithAudience("admin-api"),
	admintoken.WithMaxClockSkew(30*time.Second),
	admintoken.WithDefaultTTL(15*time.Minute),
)
if err != nil {
	return err
}
defer codec.Close()

token, err := codec.Sign(admintoken.Claims{
	Subject: "usr_target",
	Email:   "target@example.com",
	Roles:   []string{"support"},
	ActorID: "adm_operator",
	Mode:    "read_only",
})
if err != nil {
	return err
}

claims, err := codec.Verify(token)
```

## Environment-Safe Password Verification

```go
// Store in env as: ADMIN_PASSWORD_HASH=b64:<base64(bcrypt_hash)>
if err := admintoken.VerifyBcrypt(os.Getenv("ADMIN_PASSWORD_HASH"), candidatePassword); err != nil {
	return err
}

// Or constant-time email + bcrypt verification:
if err := admintoken.VerifyCredentialBcrypt(
	os.Getenv("ADMIN_EMAIL"),
	os.Getenv("ADMIN_PASSWORD_HASH"),
	submittedEmail,
	submittedPassword,
); err != nil {
	return err
}
```

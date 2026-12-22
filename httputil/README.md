# `httputil` Package

The `httputil` package provides standardized JSON serialization, bounded single-value JSON request decoding (`DecodeJSON`, `DecodeOptionalJSON`, `DecodeJSONOptions`, `DefaultMaxJSONBodyBytes`, `ErrEmptyBody`, `ErrBodyTooLarge`, `ErrUnknownField`, `ErrNullBody`, `ErrTrailingData`, `ErrInvalidJSON`), strict real-preflight CORS (`CORS`, `CORSConfig` with `MaxAge`, `NewCORSApplier`, `MergeVaryHeaders`, `HTTPSPreviewOriginPattern`, `MatchCORSOrigin`), strict safe URL validation (`URLOptions`, `ValidateSafeURL`, `IsSafeHTTPURL`, `IsSafeHTTPSURL`), RFC 6266 / RFC 5987 filename sanitization (`SanitizeFilename`, `FormatContentDisposition`), status code responses, and domain-to-HTTP error mapping helpers across microservices with zero external dependencies.

## When to Use
- **REST API Response Writing**: Writing JSON responses (`httputil.OK`, `httputil.Created`, `httputil.NoContent`) with correct MIME types and security headers.
- **Bounded JSON Request Decoding**: Decoding required (`httputil.DecodeJSON`) or optional (`httputil.DecodeOptionalJSON`) JSON payloads with `http.MaxBytesReader` caps (default `DefaultMaxJSONBodyBytes` = 1 MiB), chunked/HTTP/2 `ContentLength == -1` empty/whitespace handling, unknown-field rejection (`DisallowUnknownFields`), optional top-level `null` rejection (`RejectNull`), and trailing-token rejection (`ErrTrailingData`).
- **Hardened CORS, Syntactic URL & RFC 6266 Filename Helpers**: Enforcing strict HTTPS wildcard/preview CORS (`CORS`, `HTTPSPreviewOriginPattern`, `MatchCORSOrigin`), syntactic HTTP(S) URL checks (`ValidateSafeURL`, `IsSafeHTTPURL`, `IsSafeHTTPSURL`), and BiDi/CRLF-safe download headers (`SanitizeFilename`, `FormatContentDisposition`). *(For outbound SSRF protection blocking private/loopback/metadata IPs, DNS rebinding, and redirect chains, use package `urlguard` instead.)*
- **Domain Error Translation**: Mapping rich domain errors (`apperror.Error` or any `httputil.APIError` implementation) directly to client-safe HTTP status codes and JSON envelopes via `httputil.ErrorFromDomain`.
- **Validation Error Handling**: Returning standardized 400 Bad Request error payloads with `httputil.ValidationError`.

## Why It Is Written Like That
- **Decoupled `APIError` Protocol**: Defines a minimal interface (`GetStatus() int`, `GetCode() string`, `Error() string`) so domain error packages do not need to depend on `net/http`.
- **Consistent Response Envelopes**: Guarantees all error responses follow a uniform `{"error": "...", "code": "..."}` shape across all microservices.
- **Defensive Security Headers**: Automatically applies `Content-Type: application/json; charset=utf-8` and `X-Content-Type-Options: nosniff` to prevent MIME-sniffing vulnerabilities.

## Alternatives Evaluated

| Alternative | Pros | Cons | Why We Chose `go-libs/httputil` |
|---|---|---|---|
| **Raw `json.Marshal` & `w.Write`** | Built into standard library | Verbose boilerplate; error-prone (forgetting status codes or headers); inconsistent JSON shapes | Clean one-liner helpers (`OK`, `Created`, `Error`) with built-in security headers |
| **Framework-Specific Context (`c.JSON`)** | Native to Gin/Echo | Couples transport handlers to specific web frameworks; cannot reuse in pure `net/http` handlers | Framework-agnostic: operates directly on standard `http.ResponseWriter` |
| **Ad-hoc Error Serialization** | Tailored per endpoint | Inconsistent error schemas break frontend API clients; risks leaking internal stack traces | Uniform `ErrResponse` schema with automatic safe fallback to generic 500 on unexpected errors |

---

## Quickstart

### 1. Success Responses
```go
import (
    "net/http"
    "github.com/abeta-dev/go-libs/httputil"
)

func GetUserHandler(w http.ResponseWriter, r *http.Request) {
    user, err := userService.Find(r.Context(), "123")
    if err != nil {
        httputil.ErrorFromDomain(w, err)
        return
    }

    httputil.OK(w, user) // 200 OK with application/json
}

func CreateUserHandler(w http.ResponseWriter, r *http.Request) {
    user, err := userService.Create(r.Context(), req)
    if err != nil {
        httputil.ErrorFromDomain(w, err)
        return
    }

    httputil.Created(w, user) // 201 Created
}
```

### 2. Domain Error Mapping
```go
// Automatically inspects apperror.Error code:
// CodeNotFound    -> 404 Not Found {"error": "user not found", "code": "NOT_FOUND"}
// CodeConflict    -> 409 Conflict {"error": "email exists", "code": "CONFLICT"}
// Unknown/Generic -> 500 Internal Error {"error": "internal server error", "code": "INTERNAL_ERROR"}
httputil.ErrorFromDomain(w, err)
```

### 3. Bounded JSON Request Decoding
```go
var req CreateOrderRequest
if err := httputil.DecodeJSON(w, r, &req, httputil.DecodeJSONOptions{
    MaxBytes:              64 << 10,
    DisallowUnknownFields: true,
    RejectNull:            true,
}); err != nil {
    // Inspect errors.Is(err, httputil.ErrEmptyBody / ErrBodyTooLarge /
    // ErrUnknownField / ErrNullBody / ErrTrailingData / ErrInvalidJSON)
    httputil.ValidationError(w, "invalid request payload")
    return
}

// For endpoints with optional JSON bodies (safe on chunked / HTTP/2 ContentLength == -1):
present, err := httputil.DecodeOptionalJSON(w, r, &req)
```

---

## 🛡️ Edge Cases Handled
- **Chunked / HTTP/2 Empty, Null & Trailing-Token Bodies**: `DecodeOptionalJSON` and `DecodeJSON` read through `http.MaxBytesReader` instead of trusting `r.ContentLength`, safely handling `r == nil`, `r.Body == nil`, `http.NoBody`, and `r.ContentLength == -1` streams containing zero bytes or RFC 8259 JSON whitespace while rejecting non-JSON control characters, trailing tokens (`ErrTrailingData` even when `RejectNull: true` receives `null {}` or `null garbage`), and oversized whitespace floods.
- **HTML Injection Defense**: Disables HTML escaping (`SetEscapeHTML(false)`) where raw strings are intended, while enforcing `X-Content-Type-Options: nosniff` to prevent browser content sniffing.
- **Unrecognized Error Protection**: If an unexpected raw error (e.g. database connection failure) reaches `ErrorFromDomain`, it automatically obfuscates internal details and returns a safe HTTP 500 response without leaking internal database topology.

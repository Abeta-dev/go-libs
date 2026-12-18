# `health` Package

The `health` package provides standardized liveness and readiness probe handlers designed for Kubernetes and cloud load balancers.

## When to Use
- **Kubernetes Liveness Probes (`/healthz` or `/liveness`)**: Verifying that the Go runtime and HTTP server process are active and not deadlocked.
- **Kubernetes Readiness Probes (`/ready` or `/readiness`)**: Verifying that essential backing dependencies (such as PostgreSQL database pools) are reachable before routing client traffic to the pod.
- **Traffic Draining**: Failing readiness checks during graceful shutdown so load balancers stop forwarding new requests before container termination.

## Why It Is Written Like That
- **Separation of Liveness & Readiness**: Liveness never checks external dependencies (preventing cascading container restart storms when a database experiences transient latency). Readiness actively probes critical sockets using short, bounded timeouts.
- **Pluggable Pinger Interface**: Accepts any dependency implementing `Ping(ctx context.Context) error` (such as `*pgxpool.Pool` or `*sql.DB`), keeping the health package fully decoupled from specific drivers.
- **Bounded Diagnostic Timeouts**: Probes execute with strict timeout bounds (e.g. 2s) so health checks never hang or block container orchestration workers.

## Alternatives Evaluated

| Alternative | Pros | Cons | Why We Chose `go-libs/health` |
|---|---|---|---|
| **Ad-hoc Custom `/ping` Handlers** | Simple one-liner in main.go | Omits database readiness; ignores dependency failures; inconsistent response formats across services | Standardized JSON payload with status codes, timestamp, and dependency breakdown |
| **Heavy Health Check Libraries** | Many third-party integrations | Heavy dependency trees; complicated DSLs; high memory overhead | Lightweight, zero-dependency implementation using Go standard library |
| **Checking DB in Liveness Probe** | Detects broken DB | When the database hiccups, all microservice pods get killed simultaneously by K8s (catastrophic restart storm) | Strict architectural split between liveness (process alive) and readiness (ready for traffic) |

---

## Quickstart

```go
import (
	"context"
	"net/http"
	"time"

	"github.com/abeta-dev/go-libs/health"
)

svc := health.New(
	health.WithBuildInfo(health.BuildInfo{Version: "1.0.0", Commit: "abc123"}),
	health.WithMetadata(map[string]any{"region": "us-east-1"}),
	health.WithTimeout(2*time.Second),
	health.WithRedactErrors(true), // redact raw dependency errors on public readiness probes
	health.WithChecker("db", func(ctx context.Context) error {
		return dbPool.Ping(ctx)
	}),
)

mux := http.NewServeMux()
mux.HandleFunc("/healthz", health.LivenessHandler)   // GET & zero-body HEAD
mux.HandleFunc("/readyz", svc.Handler)               // GET & zero-body HEAD
```

---

## 🛡️ Edge Cases Handled
- **Build Metadata & Custom Options**: Attach service build coordinates and custom metadata via `BuildInfo`, `WithBuildInfo`, `WithMetadata`, `WithTimeout`, and `WithRedactErrors`.
- **DB Connection Zombie State**: Readiness checks run in parallel under a bounded timeout (`WithTimeout`, default `2s`). If any dependency fails or times out, `/readyz` returns HTTP `503 Service Unavailable`.
- **Error Redaction (`WithRedactErrors`)**: Redacts raw `err.Error()` strings on unauthenticated readiness endpoints so internal hostnames, credentials, or SQL states never leak.
- **Zero-Body `HEAD` & Lock-Free Runtime Metrics**: `LivenessHandler`, `ReadinessHandler`, and `Handler` honor `HEAD` probes by writing status and headers with zero response body, and read memory stats via lock-free `runtime/metrics` (avoiding STW `runtime.ReadMemStats` pauses).
- **Cascading Restart Storm Prevention**: Liveness checks never touch external databases or networks, ensuring Kubernetes does not restart healthy containers during downstream outages.

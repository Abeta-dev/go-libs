# `deltasync`

Zero-dependency Depth-0 generic Last-Write-Wins (LWW) bidirectional delta synchronization engine for local-first and multi-device applications.

## Features

- **Generic Type-Safe Records (`Record` / `MergeResult` / `MergeStats`)**: Domain-agnostic versioned `Record` entries carrying `SyncID`, `EntityType`, generic `Payload T`, `UpdatedAtMs`, `Deleted` tombstone flag, and `OriginDeviceID`.
- **Deterministic LWW Resolution (`MergeLWW`)**: Higher `UpdatedAtMs` wins; exact timestamp ties dedupe identical metadata, otherwise favor `Deleted == true` (preventing zombie resurrection), then lexicographically higher `OriginDeviceID`.
- **Deterministic Outgoing Deltas & Cursor**: Returns sorted `Outgoing` deltas (`UpdatedAtMs > sinceCursorMs && OriginDeviceID != deviceID`) and updated `NextCursorMs` without mutating the caller's input map.
- **Server-Side Trust Defaults**: Incoming `UpdatedAtMs` values more than `DefaultMaxClockSkew` ahead of server time are clamped (`WithMaxClockSkew`, `WithClock`), and each accepted record's `OriginDeviceID` is stamped with the authenticated `deviceID` argument so a client cannot impersonate another device. Pass `WithStampOrigin(false)` only when relaying records from a trusted peer.
- **Tombstone Compaction (`PruneTombstones`)**: Safely sweeps expired tombstones strictly older than a retention watermark.

## Usage

```go
res := deltasync.MergeLWW(localRecords, incomingRecords, peerDeviceID, sinceCursorMs, allowedTypes)
pruned := deltasync.PruneTombstones(res.Merged, cutoffMs)
```

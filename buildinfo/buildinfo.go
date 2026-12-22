// SPDX-License-Identifier: MIT

// Package buildinfo provides zero-dependency process build metadata extraction
// from runtime/debug.ReadBuildInfo (including Go VCS revision, timestamp, and
// dirty-tree flags), deterministic override merging for linker-injected flags,
// HTTP-safe response header formatting, and flat map adapters for health
// endpoints and metrics labels.
package buildinfo

import (
	"runtime"
	"runtime/debug"
	"strings"
)

const (
	shortCommitLen    = 7
	maxHeaderValueLen = 128
	defaultAppVersion = "dev"
)

var readBuildInfo = debug.ReadBuildInfo

// Info describes the compiled binary version, VCS provenance, Go toolchain,
// and optional extra key-value tags.
type Info struct {
	Version    string            `json:"version,omitempty"`
	Commit     string            `json:"commit,omitempty"`
	BuildTime  string            `json:"build_time,omitempty"`
	GoVersion  string            `json:"go_version,omitempty"`
	ModulePath string            `json:"module_path,omitempty"`
	Dirty      bool              `json:"dirty,omitempty"`
	Extra      map[string]string `json:"extra,omitempty"`
}

// Current extracts build metadata from the running Go binary via
// runtime/debug.ReadBuildInfo, populating GoVersion, ModulePath, Version
// (excluding "(devel)"), Commit (vcs.revision), BuildTime (vcs.time), and
// Dirty (vcs.modified).
func Current() Info {
	info := Info{
		GoVersion: runtime.Version(),
	}
	bi, ok := readBuildInfo()
	if !ok || bi == nil {
		return info
	}
	if bi.GoVersion != "" {
		info.GoVersion = bi.GoVersion
	}
	if bi.Main.Path != "" {
		info.ModulePath = bi.Main.Path
	}
	if bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		info.Version = bi.Main.Version
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			info.Commit = s.Value
		case "vcs.time":
			info.BuildTime = s.Value
		case "vcs.modified":
			info.Dirty = s.Value == "true"
		}
	}
	return info
}

// Merge overlays non-empty fields from overrides onto base (for example,
// combining Current() with -ldflags-injected version and build timestamp).
// Input Extra maps are never mutated.
func Merge(base, overrides Info) Info {
	out := Info{
		Version:    pickNonBlank(overrides.Version, base.Version),
		Commit:     pickNonBlank(overrides.Commit, base.Commit),
		BuildTime:  pickNonBlank(overrides.BuildTime, base.BuildTime),
		GoVersion:  pickNonBlank(overrides.GoVersion, base.GoVersion),
		ModulePath: pickNonBlank(overrides.ModulePath, base.ModulePath),
		Dirty:      base.Dirty || overrides.Dirty,
	}
	if len(base.Extra) > 0 || len(overrides.Extra) > 0 {
		merged := make(map[string]string, len(base.Extra)+len(overrides.Extra))
		copyTrimmedExtra(merged, base.Extra)
		copyTrimmedExtra(merged, overrides.Extra)
		if len(merged) > 0 {
			out.Extra = merged
		}
	}
	return out
}

func copyTrimmedExtra(dst, src map[string]string) {
	for k, v := range src {
		tk := strings.TrimSpace(k)
		tv := strings.TrimSpace(v)
		if tk != "" && tv != "" {
			dst[tk] = tv
		}
	}
}

// ShortCommit returns up to the first 7 Unicode runes of the trimmed Commit hash.
func (i Info) ShortCommit() string {
	c := strings.TrimSpace(i.Commit)
	runes := []rune(c)
	if len(runes) > shortCommitLen {
		return string(runes[:shortCommitLen])
	}
	return c
}

// AppVersion returns a compact identifier suitable for X-App-Version headers
// or cache-busting: Version if non-empty, else ShortCommit(), else "dev".
func (i Info) AppVersion() string {
	if v := strings.TrimSpace(i.Version); v != "" {
		return v
	}
	if sc := i.ShortCommit(); sc != "" {
		return sc
	}
	return defaultAppVersion
}

// HeaderValue returns a sanitized, single-token, length-bounded HTTP response
// header value (at most 128 bytes) suitable for X-App-Version, X-API-Version,
// or X-Build-Version headers.
//
// Both Version and Commit are restricted to RFC 9110 Section 5.6.2 HTTP token
// characters (tchar), rejecting whitespace, control characters (CR, LF, NUL,
// DEL), non-ASCII / obs-text / BiDi bytes, and HTTP delimiters (semicolons,
// commas, quotes, backslashes, colons, parentheses, etc.). Once any token byte
// has been accepted, scanning stops at CR, LF, or NUL so injected header lines
// are discarded rather than concatenated. The commit is truncated to 7
// characters. When both sanitized version and short commit are non-empty,
// distinct, and version does not already contain an exact "+<shortCommit>" or
// matching commit-prefix metadata segment, HeaderValue returns
// "<version>+<shortCommit>" (clamped to 128 bytes without trailing "+"). When
// only one is present it returns that component, falling back to "dev" when
// both are empty.
func (i Info) HeaderValue() string {
	version := sanitizeHeaderToken(i.Version)
	commit := sanitizeHeaderToken(i.Commit)
	shortCommit := commit
	if len(shortCommit) > shortCommitLen {
		shortCommit = shortCommit[:shortCommitLen]
	}

	switch {
	case version != "" && shortCommit != "":
		if version == shortCommit || version == commit || containsPlusCommit(version, commit, shortCommit) {
			return version
		}
		maxVerLen := maxHeaderValueLen - 1 - len(shortCommit)
		if len(version) > maxVerLen {
			version = strings.TrimRight(version[:maxVerLen], "+")
			if version == "" {
				return shortCommit
			}
		}
		return version + "+" + shortCommit
	case version != "":
		return version
	case shortCommit != "":
		return shortCommit
	default:
		return defaultAppVersion
	}
}

// Map returns a flat string map of all populated build metadata fields and
// Extra entries, ready for structured logs or metric labels.
func (i Info) Map() map[string]string {
	out := make(map[string]string, len(i.Extra)+6)
	for k, v := range i.Extra {
		tk := strings.TrimSpace(k)
		tv := strings.TrimSpace(v)
		if tk != "" && tv != "" {
			out[tk] = tv
		}
	}
	if v := strings.TrimSpace(i.Version); v != "" {
		out["version"] = v
	}
	if v := strings.TrimSpace(i.Commit); v != "" {
		out["commit"] = v
	}
	if v := strings.TrimSpace(i.BuildTime); v != "" {
		out["build_time"] = v
	}
	if v := strings.TrimSpace(i.GoVersion); v != "" {
		out["go_version"] = v
	}
	if v := strings.TrimSpace(i.ModulePath); v != "" {
		out["module_path"] = v
	}
	if i.Dirty {
		out["dirty"] = "true"
	}
	return out
}

// AnyMap returns Map() converted to map[string]any so it plugs directly into
// health.WithMetadata.
func (i Info) AnyMap() map[string]any {
	m := i.Map()
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func pickNonBlank(primary, fallback string) string {
	if trimmed := strings.TrimSpace(primary); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(fallback)
}

func sanitizeHeaderToken(s string) string {
	if len(s) <= maxHeaderValueLen {
		clean := true
		for i := 0; i < len(s); i++ {
			if !isHeaderTChar(s[i]) {
				clean = false
				break
			}
		}
		if clean {
			return s
		}
	}

	var buf [maxHeaderValueLen]byte
	n := 0
	for i := 0; i < len(s) && n < maxHeaderValueLen; i++ {
		b := s[i]
		if isHeaderTChar(b) {
			buf[n] = b
			n++
			continue
		}
		if n > 0 && (b == '\r' || b == '\n' || b == 0) {
			break
		}
	}
	if n == 0 {
		return ""
	}
	return string(buf[:n])
}

// isHeaderTChar reports whether b is an RFC 9110 Section 5.6.2 HTTP token
// character (tchar), excluding all control bytes, whitespace, non-ASCII /
// obs-text bytes, and HTTP delimiters.
func isHeaderTChar(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func containsPlusCommit(version, commit, shortCommit string) bool {
	for rest := version; ; {
		idx := strings.IndexByte(rest, '+')
		if idx < 0 {
			return false
		}
		rest = rest[idx+1:]
		seg := rest
		if next := strings.IndexByte(seg, '+'); next >= 0 {
			seg = seg[:next]
		}
		if seg == shortCommit || (len(seg) >= len(shortCommit) && strings.HasPrefix(commit, seg)) {
			return true
		}
	}
}

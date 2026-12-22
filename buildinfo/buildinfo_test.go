// SPDX-License-Identifier: MIT

package buildinfo_test

import (
	"bytes"
	"fmt"
	"net/http"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/abeta-dev/go-libs/buildinfo"
)

func TestCurrent(t *testing.T) {
	// Live ReadBuildInfo smoke check.
	live := buildinfo.Current()
	if live.GoVersion == "" {
		t.Fatal("Current().GoVersion is empty")
	}

	// Missing build info falls back to runtime.Version().
	buildinfo.SetReadBuildInfoForTest(func() (*debug.BuildInfo, bool) {
		return nil, false
	})
	defer buildinfo.ResetReadBuildInfoForTest()

	missing := buildinfo.Current()
	if missing.GoVersion != runtime.Version() || missing.Version != "" {
		t.Fatalf("missing buildinfo = %+v", missing)
	}

	// Populated VCS and module settings.
	buildinfo.SetReadBuildInfoForTest(func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			GoVersion: "go1.26.0",
			Main: debug.Module{
				Path:    "github.com/example/svc",
				Version: "v1.4.2",
			},
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "abcdef1234567890"},
				{Key: "vcs.time", Value: "2026-12-17T10:00:00Z"},
				{Key: "vcs.modified", Value: "true"},
			},
		}, true
	})

	info := buildinfo.Current()
	if info.Version != "v1.4.2" ||
		info.Commit != "abcdef1234567890" ||
		info.BuildTime != "2026-12-17T10:00:00Z" ||
		info.GoVersion != "go1.26.0" ||
		info.ModulePath != "github.com/example/svc" ||
		!info.Dirty {
		t.Fatalf("Current() = %+v", info)
	}
}

func TestMergeShortCommitAppVersionAndMaps(t *testing.T) {
	t.Parallel()

	base := buildinfo.Info{
		Version:    "",
		Commit:     "1234567890abcdef",
		GoVersion:  "go1.26.0",
		ModulePath: "github.com/example/api",
		Extra:      map[string]string{"env": "staging", "blank": "   "},
	}
	overrides := buildinfo.Info{
		Version:   "v2.0.0",
		BuildTime: "2026-12-17T12:00:00Z",
		Dirty:     true,
		Extra:     map[string]string{"env": "prod", "region": "ap-south-1", "  ": "ignored"},
	}

	merged := buildinfo.Merge(base, overrides)
	if merged.Version != "v2.0.0" ||
		merged.Commit != "1234567890abcdef" ||
		merged.BuildTime != "2026-12-17T12:00:00Z" ||
		merged.GoVersion != "go1.26.0" ||
		merged.ModulePath != "github.com/example/api" ||
		!merged.Dirty {
		t.Fatalf("Merge() = %+v", merged)
	}
	if base.Extra["env"] != "staging" {
		t.Fatal("Merge mutated base.Extra")
	}
	if merged.Extra["env"] != "prod" || merged.Extra["region"] != "ap-south-1" {
		t.Fatalf("merged.Extra = %+v", merged.Extra)
	}

	if merged.ShortCommit() != "1234567" {
		t.Fatalf("ShortCommit() = %q", merged.ShortCommit())
	}
	if (buildinfo.Info{Commit: "abc"}).ShortCommit() != "abc" {
		t.Fatal("short commit <= 7 mismatch")
	}

	if merged.AppVersion() != "v2.0.0" {
		t.Fatalf("AppVersion(version) = %q", merged.AppVersion())
	}
	if base.AppVersion() != "1234567" {
		t.Fatalf("AppVersion(commit) = %q", base.AppVersion())
	}
	if (buildinfo.Info{}).AppVersion() != "dev" {
		t.Fatal("AppVersion(empty) != dev")
	}

	m := merged.Map()
	if m["version"] != "v2.0.0" || m["commit"] != "1234567890abcdef" ||
		m["build_time"] != "2026-12-17T12:00:00Z" || m["go_version"] != "go1.26.0" ||
		m["module_path"] != "github.com/example/api" || m["dirty"] != "true" ||
		m["env"] != "prod" || m["region"] != "ap-south-1" {
		t.Fatalf("Map() = %+v", m)
	}
	if _, exists := m["blank"]; exists {
		t.Fatalf("blank Extra value should be omitted from Map(): %+v", m)
	}

	am := merged.AnyMap()
	if am["version"] != "v2.0.0" || am["region"] != "ap-south-1" {
		t.Fatalf("AnyMap() = %+v", am)
	}

	// Asymmetric whitespace keys in base.Extra and overrides.Extra merge deterministically without duplicates,
	// Extra values are trimmed in Map(), and ShortCommit slices UTF-8 runes safely.
	asym := buildinfo.Merge(
		buildinfo.Info{Extra: map[string]string{" env ": "staging", "   ": "dropped"}},
		buildinfo.Info{Commit: "éééééééé", Extra: map[string]string{"env": "  prod  "}},
	)
	if len(asym.Extra) != 1 || asym.Map()["env"] != "prod" {
		t.Fatalf("asymmetric Merge/Map = (%+v, %+v)", asym.Extra, asym.Map())
	}
	if asym.ShortCommit() != "ééééééé" {
		t.Fatalf("UTF-8 ShortCommit() = %q", asym.ShortCommit())
	}
	// Whitespace-only overrides.Extra[k] must NOT wipe a non-blank base.Extra[k].
	preserved := buildinfo.Merge(
		buildinfo.Info{Extra: map[string]string{"env": "prod", "tier": "core"}},
		buildinfo.Info{Extra: map[string]string{"env": "   ", "tier": "\t\n"}},
	)
	if preserved.Extra["env"] != "prod" || preserved.Extra["tier"] != "core" {
		t.Fatalf("whitespace override wiped base.Extra: %+v", preserved.Extra)
	}
	if pm := preserved.Map(); pm["env"] != "prod" || pm["tier"] != "core" {
		t.Fatalf("preserved.Map() = %+v", pm)
	}
	// Direct Info.Map() skips blank values without Merge.
	if bm := base.Map(); bm["env"] != "staging" || bm["blank"] != "" {
		t.Fatalf("base.Map() = %+v", bm)
	}
}

func TestHeaderValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		info buildinfo.Info
		want string
	}{
		{
			name: "version and full commit",
			info: buildinfo.Info{Version: "1.4.2", Commit: "a1b2c3d4e5f6"},
			want: "1.4.2+a1b2c3d",
		},
		{
			name: "v-prefixed version and full commit",
			info: buildinfo.Info{Version: "v1.4.2", Commit: "a1b2c3d4e5f6"},
			want: "v1.4.2+a1b2c3d",
		},
		{
			name: "version and short commit under 7 chars",
			info: buildinfo.Info{Version: "v1.4.2-rc.1", Commit: "abc12"},
			want: "v1.4.2-rc.1+abc12",
		},
		{
			name: "version only",
			info: buildinfo.Info{Version: "v2.1.0"},
			want: "v2.1.0",
		},
		{
			name: "commit only full hash",
			info: buildinfo.Info{Commit: "9f8e7d6c5b4a"},
			want: "9f8e7d6",
		},
		{
			name: "commit only short hash",
			info: buildinfo.Info{Commit: "abc"},
			want: "abc",
		},
		{
			name: "empty falls back to dev",
			info: buildinfo.Info{},
			want: "dev",
		},
		{
			name: "dirty flag does not break formatting",
			info: buildinfo.Info{Version: "v1.4.2", Commit: "a1b2c3d4e5f6", Dirty: true},
			want: "v1.4.2+a1b2c3d",
		},
		{
			name: "version equal to short commit avoids duplication",
			info: buildinfo.Info{Version: "a1b2c3d", Commit: "a1b2c3d4e5f6"},
			want: "a1b2c3d",
		},
		{
			name: "version equal to full commit avoids duplication",
			info: buildinfo.Info{Version: "a1b2c3d4e5f6", Commit: "a1b2c3d4e5f6"},
			want: "a1b2c3d4e5f6",
		},
		{
			name: "version already suffixed with short commit",
			info: buildinfo.Info{Version: "v1.4.2+a1b2c3d", Commit: "a1b2c3d4e5f6"},
			want: "v1.4.2+a1b2c3d",
		},
		{
			name: "version already suffixed with full commit",
			info: buildinfo.Info{Version: "1.4.2+a1b2c3d4e5f6", Commit: "a1b2c3d4e5f6"},
			want: "1.4.2+a1b2c3d4e5f6",
		},
		{
			name: "version with multiple pluses already containing short commit",
			info: buildinfo.Info{Version: "v1.4.2+build.42+a1b2c3d", Commit: "a1b2c3d4e5f6"},
			want: "v1.4.2+build.42+a1b2c3d",
		},
		{
			name: "version with unrelated plus metadata appends short commit",
			info: buildinfo.Info{Version: "v1.4.2+build.42", Commit: "a1b2c3d4e5f6"},
			want: "v1.4.2+build.42+a1b2c3d",
		},
		{
			name: "strips CRLF NUL control chars spaces and non-ASCII from version and commit",
			info: buildinfo.Info{
				Version: "  v1.4.2\r\n\x00\t\x1b\x7f\u0085\u2028\u2029  ",
				Commit:  " \x00\r\na1b2 c3d\te5f6\xff ",
			},
			want: "v1.4.2+a1b2c3d",
		},
		{
			name: "neutralizes CRLF header injection payload",
			info: buildinfo.Info{
				Version: "v1.4.2\r\nX-Injected: evil",
				Commit:  "a1b2c3d4e5f6",
			},
			want: "v1.4.2X-Injected:evil+a1b2c3d",
		},
		{
			name: "already suffixed after sanitization avoids duplication",
			info: buildinfo.Info{
				Version: " v1.4.2+a1b2c3d\r\n",
				Commit:  "\x00a1b2c3d4e5f6\n",
			},
			want: "v1.4.2+a1b2c3d",
		},
		{
			name: "control-only version falls back to sanitized commit",
			info: buildinfo.Info{
				Version: "\r\n\x00\t \x7f\u2028",
				Commit:  " \r\n1234567890 ",
			},
			want: "1234567",
		},
		{
			name: "control-only commit falls back to sanitized version",
			info: buildinfo.Info{
				Version: " 1.4.2\n",
				Commit:  "\r\n\x00\t \x7féé",
			},
			want: "1.4.2",
		},
		{
			name: "control and whitespace only fields fall back to dev",
			info: buildinfo.Info{
				Version: " \r\n\x00\t\x1f\x7f\u0085\u2028\u2029 ",
				Commit:  " \x00\r\n\t ",
			},
			want: "dev",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.info.HeaderValue()
			if got != tc.want {
				t.Fatalf("HeaderValue() = %q, want %q", got, tc.want)
			}
			for i := 0; i < len(got); i++ {
				if got[i] < 0x21 || got[i] > 0x7e {
					t.Fatalf("HeaderValue() = %q contains unsafe byte 0x%02x at index %d", got, got[i], i)
				}
			}
			h := make(http.Header)
			h.Set("X-App-Version", got)
			if h.Get("X-App-Version") != tc.want {
				t.Fatalf("http.Header X-App-Version = %q, want %q", h.Get("X-App-Version"), tc.want)
			}
			var wire bytes.Buffer
			if err := h.Write(&wire); err != nil {
				t.Fatalf("http.Header.Write failed: %v", err)
			}
			wantWire := "X-App-Version: " + tc.want + "\r\n"
			if wire.String() != wantWire {
				t.Fatalf("wire header = %q, want %q", wire.String(), wantWire)
			}
		})
	}
}

func ExampleMerge() {
	info := buildinfo.Merge(
		buildinfo.Info{Commit: "9f8e7d6c5b4a", GoVersion: "go1.26.0"},
		buildinfo.Info{Version: "v1.0.0"},
	)
	fmt.Println(info.AppVersion(), info.ShortCommit())
	// Output:
	// v1.0.0 9f8e7d6
}

func ExampleInfo_HeaderValue() {
	info := buildinfo.Merge(
		buildinfo.Info{Commit: "a1b2c3d4e5f6"},
		buildinfo.Info{Version: "v1.4.2"},
	)
	fmt.Println(info.HeaderValue())
	// Output:
	// v1.4.2+a1b2c3d
}

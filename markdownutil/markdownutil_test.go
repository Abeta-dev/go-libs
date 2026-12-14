// SPDX-License-Identifier: MIT

package markdownutil_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/markdownutil"
)

func TestDefaultLinkValidator(t *testing.T) {
	t.Parallel()

	valid := []string{
		"https://example.com/docs",
		"http://example.com/page?a=1#top",
		"HTTPS://EXAMPLE.COM",
		"mailto:support@example.com",
		"  https://example.com/trimmed  ",
	}
	for _, u := range valid {
		if !markdownutil.DefaultLinkValidator(u) {
			t.Errorf("DefaultLinkValidator(%q) = false, want true", u)
		}
	}

	invalid := []string{
		"",
		"   ",
		"javascript:alert(1)",
		"JaVaScRiPt:alert(1)",
		"java\tscript:alert(1)",
		"java\nscript:alert(1)",
		"https://example.com/a\x7fb",
		"https://example.com/with space",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"file:///etc/passwd",
		"https://",
		"http://",
		"mailto:",
		"/relative/path",
		"//protocol-relative.example.com",
		"http://[::1",
	}
	for _, u := range invalid {
		if markdownutil.DefaultLinkValidator(u) {
			t.Errorf("DefaultLinkValidator(%q) = true, want false", u)
		}
	}
}

func TestSanitizeLinksAndExtractLinks(t *testing.T) {
	t.Parallel()

	t.Run("empty_and_plain_text", func(t *testing.T) {
		if got := markdownutil.SanitizeLinks(""); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
		if links := markdownutil.ExtractLinks(""); links != nil {
			t.Fatalf("got %v, want nil", links)
		}
		plain := `Plain \[escaped](javascript:alert(1)) and [not a link] text`
		if got := markdownutil.SanitizeLinks(plain); got != plain {
			t.Fatalf("got %q, want %q", got, plain)
		}
	})

	t.Run("safe_and_unsafe_links", func(t *testing.T) {
		md := `See [Docs](https://example.com/docs "API Docs"), [Wiki](https://en.wikipedia.org/wiki/Go_(programming_language)), [Email](mailto:ops@example.com), [Angle](<https://example.com/a(b)>), and [Bad](javascript:alert(1)) plus [Data](data:text/html,hi) and [Empty]() and [Space](https://example.com bad) and [UnclosedAngle](<https://example.com).`
		got := markdownutil.SanitizeLinks(md)
		want := `See [Docs](https://example.com/docs "API Docs"), [Wiki](https://en.wikipedia.org/wiki/Go_(programming_language)), [Email](mailto:ops@example.com), [Angle](<https://example.com/a(b)>), and Bad plus Data and Empty and Space and UnclosedAngle.`
		if got != want {
			t.Fatalf("SanitizeLinks mismatch:\ngot:  %s\nwant: %s", got, want)
		}

		links := markdownutil.ExtractLinks(md)
		wantLinks := []markdownutil.Link{
			{Text: "Docs", URL: "https://example.com/docs"},
			{Text: "Wiki", URL: "https://en.wikipedia.org/wiki/Go_(programming_language)"},
			{Text: "Email", URL: "mailto:ops@example.com"},
			{Text: "Angle", URL: "https://example.com/a(b)"},
		}
		if !reflect.DeepEqual(links, wantLinks) {
			t.Fatalf("ExtractLinks mismatch:\ngot:  %#v\nwant: %#v", links, wantLinks)
		}
	})

	t.Run("nested_brackets_and_double_xss", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{
				in:   `[outer [inner]](https://example.com)`,
				want: `[outer [inner]](https://example.com)`,
			},
			{
				in:   `[a [b](javascript:x)](javascript:y)`,
				want: `a b`,
			},
			{
				in:   `[a [b](https://ok.com)](javascript:y)`,
				want: `a [b](https://ok.com)`,
			},
			{
				in:   `[Click](  JaVaScRiPt:alert(1)  )`,
				want: `Click`,
			},
			{
				in:   `[TitleSingle](https://example.com 'quoted')`,
				want: `[TitleSingle](https://example.com 'quoted')`,
			},
			{
				in:   `[EscAngle](<https://example.com/a\>b>)`,
				want: `[EscAngle](<https://example.com/a\>b>)`,
			},
			{
				in:   `[AngleTitle](<https://example.com/doc> "say \"hi\"")`,
				want: `[AngleTitle](<https://example.com/doc> "say \"hi\"")`,
			},
			{
				in:   `[AngleTrailingGarbage](<https://example.com/doc> bad_tail)`,
				want: `AngleTrailingGarbage`,
			},
			{
				in:   `[InjectedTitle](https://example.com "a" onclick="alert(1)")`,
				want: `InjectedTitle`,
			},
			{
				in:   `[EscapedTitle](https://example.com "say \"hi\"")`,
				want: `[EscapedTitle](https://example.com "say \"hi\"")`,
			},
			{
				in:   `[[click]](bad)(javascript:alert(1))`,
				want: `click`,
			},
			{
				in:   `[click][](bad)(javascript:alert(1))`,
				want: `click`,
			},
			{
				in:   `[[[click]]](bad1)(bad2)(javascript:alert(1))`,
				want: `click`,
			},
			{
				in:   `[click] text [](bad)(javascript:alert(1))`,
				want: `[click] text (javascript:alert(1))`,
			},
			{
				in:   `[[click]](bad)(https://example.com)`,
				want: `[click](https://example.com)`,
			},
			{
				in:   `[![badge](https://example.com/badge.svg)](https://example.com)`,
				want: `[![badge](https://example.com/badge.svg)](https://example.com)`,
			},
			{
				in:   `![img][](bad)(javascript:alert(1))`,
				want: `!img`,
			},
			{
				in:   `[AbortNewline](<https://example.com` + "\n" + `>)`,
				want: `AbortNewline`,
			},
			{
				in:   `[AbortLT](<https://example.com<bad>)`,
				want: `AbortLT`,
			},
			{
				in:   `[EscParen](https://example.com/a\)b)`,
				want: `[EscParen](https://example.com/a\)b)`,
			},
			{
				in:   `[UnclosedAngleEOF](<https://example.com`,
				want: `[UnclosedAngleEOF](<https://example.com`,
			},
		}
		for _, tc := range cases {
			if got := markdownutil.SanitizeLinks(tc.in); got != tc.want {
				t.Errorf("SanitizeLinks(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}

		// Verify escaped angle destination extraction does not truncate at `\>`,
		// and verify linked image badges + nested link extraction bounds.
		escLinks := markdownutil.ExtractLinks(`[EscAngle](<https://example.com/a\>b>)`)
		wantEsc := []markdownutil.Link{{Text: "EscAngle", URL: `https://example.com/a\>b`}}
		if !reflect.DeepEqual(escLinks, wantEsc) {
			t.Fatalf("ExtractLinks escaped angle = %#v, want %#v", escLinks, wantEsc)
		}

		badgeLinks := markdownutil.ExtractLinks(`[![badge](https://example.com/badge.svg)](https://example.com)`)
		wantBadge := []markdownutil.Link{
			{Text: "badge", URL: "https://example.com/badge.svg"},
			{Text: "![badge](https://example.com/badge.svg)", URL: "https://example.com"},
		}
		if !reflect.DeepEqual(badgeLinks, wantBadge) {
			t.Fatalf("ExtractLinks badge = %#v, want %#v", badgeLinks, wantBadge)
		}

		nestedImgLinks := markdownutil.ExtractLinks(`![![a](https://example.com/1)](https://example.com/2)`)
		wantNestedImg := []markdownutil.Link{{Text: "a", URL: "https://example.com/1"}}
		if !reflect.DeepEqual(nestedImgLinks, wantNestedImg) {
			t.Fatalf("ExtractLinks nested image = %#v, want %#v", nestedImgLinks, wantNestedImg)
		}

		nestedLinkLinks := markdownutil.ExtractLinks(`[outer [inner](https://example.com/1)](https://example.com/2)`)
		wantNestedLink := []markdownutil.Link{{Text: "inner", URL: "https://example.com/1"}}
		if !reflect.DeepEqual(nestedLinkLinks, wantNestedLink) {
			t.Fatalf("ExtractLinks nested link = %#v, want %#v", nestedLinkLinks, wantNestedLink)
		}
	})

	t.Run("custom_and_nil_validator", func(t *testing.T) {
		md := `[Rel](/docs) [Ext](https://example.com)`
		allowRelative := func(rawURL string) bool {
			return strings.HasPrefix(rawURL, "/")
		}
		got := markdownutil.SanitizeLinks(md, allowRelative)
		if got != `[Rel](/docs) Ext` {
			t.Fatalf("custom validator SanitizeLinks = %q", got)
		}
		extracted := markdownutil.ExtractLinks(md, allowRelative)
		if !reflect.DeepEqual(extracted, []markdownutil.Link{{Text: "Rel", URL: "/docs"}}) {
			t.Fatalf("custom validator ExtractLinks = %#v", extracted)
		}
		// Nil validator falls back to DefaultLinkValidator
		if gotNil := markdownutil.SanitizeLinks(md, nil); gotNil != `Rel [Ext](https://example.com)` {
			t.Fatalf("nil validator fallback = %q", gotNil)
		}
	})

	t.Run("linear_time_adversarial_inputs", func(t *testing.T) {
		payloads := []string{
			strings.Repeat("[", 100_000),
			"[a]" + strings.Repeat("(", 100_000),
			strings.Repeat("(<", 50_000),
			strings.Repeat("[a](", 25_000) + "javascript:alert(1)",
			strings.Repeat("[", 15_000) + "a" + strings.Repeat("](https://a.com)", 15_000),
			strings.Repeat("[a", 15_000) + strings.Repeat("](javascript:x)", 15_000),
			strings.Repeat("[", 15_000) + "click" + strings.Repeat("]", 15_000) + strings.Repeat("(bad)", 15_000),
		}
		start := time.Now()
		for _, p := range payloads {
			_ = markdownutil.SanitizeLinks(p)
			_ = markdownutil.ExtractLinks(p)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("adversarial payloads took too long (%v); possible quadratic regression", elapsed)
		}
	})
}

// SPDX-License-Identifier: MIT

package piimask_test

import (
	"slices"
	"testing"

	"github.com/abeta-dev/go-libs/piimask"
)

func FuzzScrubText(f *testing.F) {
	f.Add("Contact alice@example.com or +1-202-555-0199", "")
	f.Add("OTP is 482910; https://api.whatsapp.com/send?phone=919876543210", "[masked]")
	f.Add("DM wa.link/abc123 or https://chat.whatsapp.com/InviteCode123", "[contact hidden]")
	f.Add("`https://wa.link/abc123` {chat.whatsapp.com/Invite99#frag} caféwa.link/abc", "keep \uE000\uE002")
	f.Add("\uE000\uE001\uE001\uE001\uE001\uE001\uE001\uE001 alice@example.com", "redacted@invalid.local")
	f.Add("tel:+91 98765 43210 mailto:a@b.co ABCDE1234F 2345 6789 0123", "[X]")
	f.Add("", "[X]")

	f.Fuzz(func(t *testing.T, text, placeholder string) {
		if len(text) > 16<<10 {
			text = text[:16<<10]
		}
		if len(placeholder) > 128 {
			placeholder = placeholder[:128]
		}
		out, cats := piimask.ScrubTextWithOptions(
			text,
			piimask.WithRedactContactLinks(true),
			piimask.WithPlaceholder(placeholder),
		)
		if text == "" && (out != "" || cats != nil) {
			t.Fatalf("empty text produced (%q, %v)", out, cats)
		}
		if !slices.IsSorted(cats) {
			t.Fatalf("categories not sorted: %v", cats)
		}
		outCat, catsCat := piimask.ScrubTextWithOptions(
			text,
			piimask.WithRedactContactLinks(true),
			piimask.WithCategoryPlaceholder(piimask.CategoryContactLink, placeholder),
			piimask.WithCategoryPlaceholder(piimask.CategoryEmail, placeholder),
		)
		if text == "" && (outCat != "" || catsCat != nil) {
			t.Fatalf("empty text (category placeholder) produced (%q, %v)", outCat, catsCat)
		}
		if !slices.IsSorted(catsCat) {
			t.Fatalf("category placeholder categories not sorted: %v", catsCat)
		}
		_, _ = piimask.ScrubOTPsAndSecrets(text)
	})
}

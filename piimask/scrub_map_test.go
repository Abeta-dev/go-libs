// SPDX-License-Identifier: MIT

package piimask_test

import (
	"testing"

	"github.com/abeta-dev/go-libs/piimask"
)

func TestScrubMap(t *testing.T) {
	t.Parallel()

	if got := piimask.ScrubMap(nil); got != nil {
		t.Fatalf("ScrubMap(nil) = %v, want nil", got)
	}

	input := map[string]any{
		"password":   "hunter2",
		"Auth_Token": "tok-123",
		"custom_ssn": "123-45-6789",
		"note":       "Your OTP is 482910 and key sk-abcdef12345678901234",
		"count":      42,
		"nested": map[string]any{
			"api_key": "secret-val",
			"message": "Bearer abcdefghijklmnopqrstuvwxyz123456",
		},
		"items": []any{
			"Code G-123456",
			map[string]any{"cvv": "999", "label": "safe"},
			100,
		},
		"tags": []string{"ok", "OTP: 778899"},
	}

	got := piimask.ScrubMap(input, "  custom_ssn ", "")

	if got["password"] != "[REDACTED]" {
		t.Fatalf("password = %v, want [REDACTED]", got["password"])
	}
	if got["Auth_Token"] != "[REDACTED]" {
		t.Fatalf("Auth_Token = %v, want [REDACTED]", got["Auth_Token"])
	}
	if got["custom_ssn"] != "[REDACTED]" {
		t.Fatalf("custom_ssn = %v, want [REDACTED]", got["custom_ssn"])
	}
	if got["note"] != "Your OTP is [REDACTED_OTP] and key [REDACTED_KEY]" {
		t.Fatalf("note = %q", got["note"])
	}
	if got["count"] != 42 {
		t.Fatalf("count = %v, want 42", got["count"])
	}

	nested := got["nested"].(map[string]any)
	if nested["api_key"] != "[REDACTED]" {
		t.Fatalf("nested.api_key = %v", nested["api_key"])
	}
	if nested["message"] != "Bearer [REDACTED_TOKEN]" {
		t.Fatalf("nested.message = %q", nested["message"])
	}

	items := got["items"].([]any)
	if items[0] != "Code [REDACTED_OTP]" {
		t.Fatalf("items[0] = %q", items[0])
	}
	innerMap := items[1].(map[string]any)
	if innerMap["cvv"] != "[REDACTED]" || innerMap["label"] != "safe" {
		t.Fatalf("items[1] = %+v", innerMap)
	}
	if items[2] != 100 {
		t.Fatalf("items[2] = %v", items[2])
	}

	tags := got["tags"].([]string)
	if tags[0] != "ok" || tags[1] != "OTP: [REDACTED_OTP]" {
		t.Fatalf("tags = %+v", tags)
	}

	// Verify input was not mutated
	if input["password"] != "hunter2" {
		t.Fatal("input map was mutated")
	}
}

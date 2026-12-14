// SPDX-License-Identifier: MIT

// Package markdownutil provides linear-time O(n) Markdown inline link
// sanitization and extraction resistant to XSS URI schemes and adversarial
// unbalanced bracket or parenthesis payloads.
//
// Zero external dependencies; built exclusively on the Go standard library.
package markdownutil

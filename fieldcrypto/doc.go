// SPDX-License-Identifier: MIT

// Package fieldcrypto provides versioned AES-256-GCM field-level encryption
// with HKDF-SHA256 key derivation, strict cryptographic domain separation
// between encryption and blind-index MAC subkeys, optional associated data
// (AAD) binding, and transparent legacy-key decryption fallback.
//
// Zero external dependencies; built exclusively on the Go standard library.
package fieldcrypto

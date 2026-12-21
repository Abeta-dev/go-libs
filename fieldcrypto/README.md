# `fieldcrypto` Package

The `fieldcrypto` package provides zero-dependency (Depth-0 pure stdlib), versioned AES-256-GCM field-level encryption with HKDF-SHA256 subkey derivation, domain-separated HMAC-SHA256 blind indexing, optional associated data (AAD) binding, and transparent legacy-key decryption fallback.

> **Choosing between `fieldcrypto` and `cryptoutil.FieldCipher`**: Use `fieldcrypto` for single-master-key HKDF-separated field encryption (`v2:<base64>`) with deterministic searchable `BlindIndex` / `VerifyBlindIndex` and legacy raw-AES migration (`WithLegacyKey`) with zero external dependencies. Use `cryptoutil.FieldCipher` when managing an explicit multi-KID keyring (`v1:<kid>:<base64>`) with `NeedsRotation` workflows alongside bcrypt/HMAC helpers.

## Features

- **HKDF-SHA256 Domain Separation (`NewKeyring`, `WithInfo`, `WithEncInfo`, `WithMACInfo`)**: Derives independent 256-bit encryption (`<info>:enc` or custom `WithEncInfo`) and blind-index MAC (`<info>:mac` or custom `WithMACInfo`) subkeys from a master key using Go standard library `crypto/hkdf`.
- **Wire-Compatibility Strategies (`WithEncoding`, `WithMACKey`, `WithBlindIndexDerivator`, `WithBlindIndexNormalizer`, `WithEmptyPassthrough`, `WithBlindIndexEmptyPassthrough`)**: Customize base64 encoding (`base64.RawStdEncoding`, `base64.RawURLEncoding`), explicit or custom-derived blind-index keys, pre-hash input normalization, and independent empty-string passthrough (for example, `WithEmptyPassthrough(true)` with `WithBlindIndexEmptyPassthrough(false)` passes `""` through `Encrypt`/`Decrypt` while still computing deterministic HMAC-SHA256 digests in `BlindIndex`) to interoperate with existing encrypted databases without re-encryption.
- **Versioned Authenticated Encryption (`Encrypt`, `Decrypt`, `EncryptWithAAD`, `DecryptWithAAD`, `WithVersionPrefix`)**: Prepends a version marker (`v2:` by default) to random-nonce AES-256-GCM ciphertexts with optional AAD context binding.
- **Deterministic Blind Indexing (`BlindIndex`, `VerifyBlindIndex`)**: Computes deterministic lowercase hex HMAC-SHA256 digests using the isolated MAC subkey and verifies digests in constant time via `hmac.Equal` so encrypted fields remain queryable without exposing raw values or reusing the encryption key.
- **Transparent Legacy Fallback & Clean Shutdown (`WithLegacyKey`, `IsEncrypted`, `Close`)**: Decrypts unversioned legacy AES-GCM ciphertexts seamlessly during key migration while `IsEncrypted` identifies values already upgraded to the active prefix and `Close` zeroizes retained in-memory MAC key bytes on shutdown.

## Usage

```go
package main

import (
	"fmt"

	"github.com/abeta-dev/go-libs/fieldcrypto"
)

func main() {
	masterKey := make([]byte, 32)
	kr, err := fieldcrypto.NewKeyring(masterKey, fieldcrypto.WithInfo("records"))
	if err != nil {
		panic(err)
	}

	ct, _ := kr.EncryptWithAAD("sensitive@example.com", []byte("row:42"))
	pt, _ := kr.DecryptWithAAD(ct, []byte("row:42"))
	idx := kr.BlindIndex("sensitive@example.com")
	fmt.Println(kr.IsEncrypted(ct), pt, len(idx))
}
```

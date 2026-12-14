# `fieldcrypto` Package

The `fieldcrypto` package provides zero-dependency (Depth-0 pure stdlib), versioned AES-256-GCM field-level encryption with HKDF-SHA256 subkey derivation, domain-separated HMAC-SHA256 blind indexing, optional associated data (AAD) binding, and transparent legacy-key decryption fallback.

> **Choosing between `fieldcrypto` and `cryptoutil.FieldCipher`**: Use `fieldcrypto` for single-master-key HKDF-separated field encryption (`v2:<base64>`) with deterministic searchable `BlindIndex` / `VerifyBlindIndex` and legacy raw-AES migration (`WithLegacyKey`) with zero external dependencies. Use `cryptoutil.FieldCipher` when managing an explicit multi-KID keyring (`v1:<kid>:<base64>`) with `NeedsRotation` workflows alongside bcrypt/HMAC helpers.

## Features

- **HKDF-SHA256 Domain Separation (`NewKeyring`, `WithInfo`)**: Derives independent 256-bit encryption (`<info>:enc`) and blind-index MAC (`<info>:mac`) subkeys from a master key using Go standard library `crypto/hkdf`.
- **Versioned Authenticated Encryption (`Encrypt`, `Decrypt`, `EncryptWithAAD`, `DecryptWithAAD`, `WithVersionPrefix`)**: Prepends a version marker (`v2:` by default) to random-nonce AES-256-GCM ciphertexts with optional AAD context binding.
- **Deterministic Blind Indexing (`BlindIndex`, `VerifyBlindIndex`)**: Computes deterministic lowercase hex HMAC-SHA256 digests using the isolated MAC subkey and verifies digests in constant time via `hmac.Equal` so encrypted fields remain queryable without exposing raw values or reusing the encryption key.
- **Transparent Legacy Fallback (`WithLegacyKey`, `IsEncrypted`)**: Decrypts unversioned legacy AES-GCM ciphertexts seamlessly during key migration while `IsEncrypted` identifies values already upgraded to the active prefix.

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

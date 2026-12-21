// SPDX-License-Identifier: MIT

package fieldcrypto_test

import (
	"fmt"

	"github.com/abeta-dev/go-libs/fieldcrypto"
)

func ExampleNewKeyring() {
	masterKey := []byte("0123456789abcdef0123456789abcdef")
	kr, err := fieldcrypto.NewKeyring(masterKey, fieldcrypto.WithInfo("records"))
	if err != nil {
		panic(err)
	}

	aad := []byte("users:42:email")
	ciphertext, err := kr.EncryptWithAAD("alice@example.com", aad)
	if err != nil {
		panic(err)
	}

	plaintext, err := kr.DecryptWithAAD(ciphertext, aad)
	if err != nil {
		panic(err)
	}

	idx := kr.BlindIndex("alice@example.com")
	fmt.Println(kr.IsEncrypted(ciphertext))
	fmt.Println(plaintext)
	fmt.Println(len(idx), kr.VerifyBlindIndex("alice@example.com", idx))
	// Output:
	// true
	// alice@example.com
	// 64 true
}

func ExampleWithBlindIndexEmptyPassthrough() {
	masterKey := []byte("0123456789abcdef0123456789abcdef")
	kr, err := fieldcrypto.NewKeyring(
		masterKey,
		fieldcrypto.WithEmptyPassthrough(true),
		fieldcrypto.WithBlindIndexEmptyPassthrough(false),
	)
	if err != nil {
		panic(err)
	}
	defer kr.Close()

	ct, _ := kr.Encrypt("")
	digest := kr.BlindIndex("")
	fmt.Println(ct == "", len(digest), kr.VerifyBlindIndex("", digest))
	// Output:
	// true 64 true
}

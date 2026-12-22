// SPDX-License-Identifier: MIT

package admintoken_test

import (
	"bytes"
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/admintoken"
)

func ExampleNewCodec() {
	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	secret := bytes.Repeat([]byte("s"), admintoken.MinSecretLength)

	codec, err := admintoken.NewCodec(
		secret,
		admintoken.WithClock(func() time.Time { return fixedNow }),
		admintoken.WithIssuer("control-plane"),
		admintoken.WithAudience("admin-api"),
		admintoken.WithPrefix("adm."),
		admintoken.WithDefaultTTL(15*time.Minute),
	)
	if err != nil {
		panic(err)
	}
	defer codec.Close()

	token, err := codec.Sign(admintoken.Claims{
		JTI:     "tok-001",
		Subject: "usr_42",
		ActorID: "adm_1",
		Mode:    "read_only",
		Roles:   []string{"support"},
	})
	if err != nil {
		panic(err)
	}

	claims, err := codec.Verify(token)
	if err != nil {
		panic(err)
	}
	fmt.Printf("sub=%s actor=%s mode=%s\n", claims.Subject, claims.ActorID, claims.Mode)
	// Output:
	// sub=usr_42 actor=adm_1 mode=read_only
}

func ExampleDecodeEnvHash() {
	encoded, err := admintoken.EncodeEnvHash([]byte("$2a$12$examplehashpayload"))
	if err != nil {
		panic(err)
	}
	decoded, err := admintoken.DecodeEnvHash(encoded)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(decoded))
	// Output:
	// $2a$12$examplehashpayload
}

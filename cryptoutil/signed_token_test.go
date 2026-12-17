// SPDX-License-Identifier: MIT

package cryptoutil_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/cryptoutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHMACSHA256Base64(t *testing.T) {
	payload := []byte(`{"event":"order.paid","id":"ord_123"}`)
	sig := cryptoutil.SignHMACSHA256Base64("whsec-key", payload)
	assert.Len(t, sig, 44)
	assert.True(t, cryptoutil.VerifyHMACSHA256Base64("whsec-key", payload, sig))
	assert.True(t, cryptoutil.VerifyHMACSHA256Base64("whsec-key", payload, "  "+sig+"  "))

	assert.False(t, cryptoutil.VerifyHMACSHA256Base64("", payload, sig))
	assert.False(t, cryptoutil.VerifyHMACSHA256Base64("wrong", payload, sig))
	assert.False(t, cryptoutil.VerifyHMACSHA256Base64("whsec-key", []byte("tampered"), sig))
	assert.False(t, cryptoutil.VerifyHMACSHA256Base64("whsec-key", payload, "short"))
	assert.False(t, cryptoutil.VerifyHMACSHA256Base64("whsec-key", payload, sig[:20]+"\n"+sig[21:]))
	assert.False(t, cryptoutil.VerifyHMACSHA256Base64("whsec-key", payload, strings.Repeat("!", 44)))
}

func TestSignedTokenCodec(t *testing.T) {
	_, err := cryptoutil.NewSignedTokenCodec(nil)
	assert.True(t, errors.Is(err, cryptoutil.ErrEmptySigningSecret))

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	secret := []byte("super-secret-signing-key-32bytes")
	codec, err := cryptoutil.NewSignedTokenCodec(
		secret,
		nil,
		cryptoutil.WithClock(func() time.Time { return now }),
		cryptoutil.WithTokenPrefix("tok_"),
		cryptoutil.WithTokenClockSkew(5*time.Second),
	)
	require.NoError(t, err)

	// Defensive copy of secret.
	secret[0] ^= 0xff

	type claims struct {
		Subject string `json:"sub"`
		Role    string `json:"role"`
	}
	in := claims{Subject: "usr_1", Role: "admin"}

	tok, err := codec.Sign(in, time.Minute)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(tok, "tok_"))

	var out claims
	require.NoError(t, codec.Verify(tok, &out))
	assert.Equal(t, in, out)
	require.NoError(t, codec.Verify(tok, nil))

	// Within clock skew passes; past skew returns ErrExpiredSignedToken.
	now = now.Add(time.Minute + 5*time.Second)
	require.NoError(t, codec.Verify(tok, &out))
	now = now.Add(time.Second)
	assert.True(t, errors.Is(codec.Verify(tok, &out), cryptoutil.ErrExpiredSignedToken))

	// Future-dated iat fails closed.
	now = time.Date(2026, 12, 17, 11, 59, 0, 0, time.UTC)
	assert.True(t, errors.Is(codec.Verify(tok, &out), cryptoutil.ErrInvalidSignedToken))

	// Destination unmarshal type error.
	now = time.Date(2026, 12, 17, 12, 0, 10, 0, time.UTC)
	var badDst int
	assert.Error(t, codec.Verify(tok, &badDst))

	// Sign error cases & nil receiver.
	var nilCodec *cryptoutil.SignedTokenCodec
	_, err = nilCodec.Sign(in, time.Minute)
	assert.True(t, errors.Is(err, cryptoutil.ErrEmptySigningSecret))
	assert.True(t, errors.Is(nilCodec.Verify(tok, &out), cryptoutil.ErrEmptySigningSecret))

	_, err = codec.Sign(in, 0)
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidTokenTTL))
	_, err = codec.Sign(make(chan int), time.Minute)
	assert.Error(t, err)

	// Malformed & tampered tokens.
	parts := strings.Split(strings.TrimPrefix(tok, "tok_"), ".")
	tamperedMAC := []byte(parts[1])
	tamperedMAC[0] ^= 0x01
	for _, bad := range []string{
		"",
		"tok_a\nb." + parts[1],
		"wrong_" + parts[0] + "." + parts[1],
		"tok_no_dot",
		"tok_." + parts[1],
		"tok_" + parts[0] + ".a.b",
		"tok_" + parts[0] + ".short",
		"tok_" + parts[0] + "." + strings.Repeat("!", 43),
		"tok_" + parts[0] + "." + string(tamperedMAC),
	} {
		assert.True(t, errors.Is(codec.Verify(bad, &out), cryptoutil.ErrInvalidSignedToken), "bad=%q", bad)
	}

	// Invalid prefix containing CR/LF fails closed at construction.
	_, err = cryptoutil.NewSignedTokenCodec(secret, cryptoutil.WithTokenPrefix("bad\nprefix_"))
	assert.True(t, errors.Is(err, cryptoutil.ErrInvalidTokenPrefix))

	// Cross-prefix MAC domain separation: prefix "ICAg" (base64url of "   ") cannot forge prefix "".
	sharedKey := []byte("shared-cross-prefix-test-secret-32b")
	prefixedCodec, err := cryptoutil.NewSignedTokenCodec(sharedKey, cryptoutil.WithClock(func() time.Time { return now }), cryptoutil.WithTokenPrefix("ICAg"))
	require.NoError(t, err)
	unprefixedCodec, err := cryptoutil.NewSignedTokenCodec(sharedKey, cryptoutil.WithClock(func() time.Time { return now }))
	require.NoError(t, err)
	forgedCandidate, err := prefixedCodec.Sign(in, time.Minute)
	require.NoError(t, err)
	assert.True(t, errors.Is(unprefixedCodec.Verify(forgedCandidate, &out), cryptoutil.ErrInvalidSignedToken))

	// Sub-millisecond TTL advances expMs past iatMs and expires after 1ms, and extreme skew does not overflow.
	subTok, err := codec.Sign(in, 500*time.Microsecond)
	require.NoError(t, err)
	require.NoError(t, codec.Verify(subTok, &out))

	maxSkewCodec, err := cryptoutil.NewSignedTokenCodec(
		sharedKey,
		cryptoutil.WithClock(func() time.Time { return now }),
		cryptoutil.WithTokenClockSkew(time.Duration(math.MaxInt64)),
	)
	require.NoError(t, err)
	maxTok, err := maxSkewCodec.Sign(in, time.Minute)
	require.NoError(t, err)
	require.NoError(t, maxSkewCodec.Verify(maxTok, &out))

	// Valid signature over non-base64 body, non-JSON body, and invalid iat/exp envelopes.
	rawSecret := []byte("secondary-secret")
	c2, err := cryptoutil.NewSignedTokenCodec(rawSecret, cryptoutil.WithClock(func() time.Time { return now }))
	require.NoError(t, err)
	signRaw := func(body string) string {
		m := hmac.New(sha256.New, rawSecret)
		_, _ = m.Write([]byte("0:." + body))
		return body + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	}
	assert.True(t, errors.Is(c2.Verify(signRaw("!!!bad-b64!!!"), &out), cryptoutil.ErrInvalidSignedToken))
	assert.True(t, errors.Is(c2.Verify(signRaw(base64.RawURLEncoding.EncodeToString([]byte("not-json"))), &out), cryptoutil.ErrInvalidSignedToken))
	assert.True(t, errors.Is(c2.Verify(signRaw(base64.RawURLEncoding.EncodeToString([]byte(`{"iat":0,"exp":100,"pl":{}}`))), &out), cryptoutil.ErrInvalidSignedToken))
	assert.True(t, errors.Is(c2.Verify(signRaw(base64.RawURLEncoding.EncodeToString([]byte(`{"iat":200,"exp":100,"pl":{}}`))), &out), cryptoutil.ErrInvalidSignedToken))
}

func ExampleSignedTokenCodec() {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	codec, _ := cryptoutil.NewSignedTokenCodec(
		[]byte("secret-key"),
		cryptoutil.WithClock(func() time.Time { return now }),
		cryptoutil.WithTokenPrefix("s1_"),
	)
	tok, _ := codec.Sign(map[string]string{"sub": "u1"}, 5*time.Minute)
	var out map[string]string
	_ = codec.Verify(tok, &out)
	fmt.Println(out["sub"])
	// Output:
	// u1
}

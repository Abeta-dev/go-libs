// SPDX-License-Identifier: MIT

package admintoken

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func testSecret(seed byte) []byte {
	return bytes.Repeat([]byte{seed}, MinSecretLength)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("entropy unavailable")
}

func TestNewCodecValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		secret  []byte
		opts    []Option
		wantErr error
	}{
		{name: "empty secret", secret: nil, wantErr: ErrWeakSecret},
		{name: "short secret", secret: bytes.Repeat([]byte{'a'}, 31), wantErr: ErrWeakSecret},
		{name: "whitespace secret", secret: bytes.Repeat([]byte{' '}, 32), wantErr: ErrWeakSecret},
		{name: "all-zero secret", secret: make([]byte, 32), wantErr: ErrWeakSecret},
		{name: "weak previous secret", secret: testSecret('a'), opts: []Option{WithPreviousSecrets([]byte("short"))}, wantErr: ErrWeakSecret},
		{name: "all-zero previous secret", secret: testSecret('a'), opts: []Option{WithPreviousSecrets(make([]byte, 32))}, wantErr: ErrWeakSecret},
		{name: "negative skew", secret: testSecret('a'), opts: []Option{WithMaxClockSkew(-time.Second)}, wantErr: ErrInvalidOption},
		{name: "excessive skew", secret: testSecret('a'), opts: []Option{WithMaxClockSkew(MaxAllowedClockSkew + time.Second)}, wantErr: ErrInvalidOption},
		{name: "non-positive default TTL", secret: testSecret('a'), opts: []Option{WithDefaultTTL(0)}, wantErr: ErrInvalidOption},
		{name: "empty domain", secret: testSecret('a'), opts: []Option{WithDomain("   ")}, wantErr: ErrInvalidOption},
		{name: "control char domain", secret: testSecret('a'), opts: []Option{WithDomain("bad\ndomain")}, wantErr: ErrInvalidOption},
		{name: "bidi char domain", secret: testSecret('a'), opts: []Option{WithDomain("bad\u202edomain")}, wantErr: ErrInvalidOption},
		{name: "invalid utf8 domain", secret: testSecret('a'), opts: []Option{WithDomain("bad\xffdomain")}, wantErr: ErrInvalidOption},
		{name: "control char prefix", secret: testSecret('a'), opts: []Option{WithPrefix("adm\r.")}, wantErr: ErrInvalidOption},
		{name: "control char issuer", secret: testSecret('a'), opts: []Option{WithIssuer("iss\x00")}, wantErr: ErrInvalidOption},
		{name: "control char audience", secret: testSecret('a'), opts: []Option{WithAudience("aud\x7f")}, wantErr: ErrInvalidOption},
		{name: "bidi mark audience", secret: testSecret('a'), opts: []Option{WithAudience("aud\u200e")}, wantErr: ErrInvalidOption},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			codec, err := NewCodec(tc.secret, tc.opts...)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("NewCodec() error = %v, want %v", err, tc.wantErr)
			}
			if codec != nil {
				t.Fatalf("expected nil codec on error")
			}
		})
	}
}

func TestCodecSignVerifyRoundTripAndImpersonation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 10, 30, 0, 123_000_000, time.UTC)
	sec := testSecret('k')
	codec, err := NewCodec(
		sec,
		nil,
		WithClock(func() time.Time { return now }),
		WithClock(nil),
		WithRandReader(nil),
		WithIssuer("auth.example"),
		WithAudience("admin-api"),
		WithPrefix("adm."),
		WithDomain("custom.admintoken.v1"),
		WithDefaultTTL(15*time.Minute),
	)
	if err != nil {
		t.Fatalf("NewCodec() error = %v", err)
	}
	defer codec.Close()

	// Mutating caller slice must not affect defensive copy inside Codec.
	sec[0] ^= 0xff

	tok, err := codec.Sign(Claims{
		Subject: "usr_target_42",
		Email:   "target@example.com",
		Roles:   []string{"support", "viewer"},
		ActorID: "adm_operator_7",
		Mode:    "read_only",
	})
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	if !codec.HasPrefix(tok) {
		t.Fatalf("HasPrefix(%q) = false, want true", tok)
	}
	if codec.HasPrefix("") || (*Codec)(nil).HasPrefix(tok) {
		t.Fatalf("HasPrefix should return false for empty token or nil codec")
	}

	got, err := codec.Verify(tok)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if got.JTI == "" || len(got.JTI) != 32 {
		t.Fatalf("expected 32-hex auto JTI, got %q", got.JTI)
	}
	if got.Subject != "usr_target_42" || got.Email != "target@example.com" ||
		got.ActorID != "adm_operator_7" || got.Mode != "read_only" ||
		got.Issuer != "auth.example" || got.Audience != "admin-api" {
		t.Fatalf("unexpected verified claims: %+v", got)
	}
	if !slices.Equal(got.Roles, []string{"support", "viewer"}) {
		t.Fatalf("Roles = %v, want [support viewer]", got.Roles)
	}
	if !got.IssuedAt.Equal(now) || !got.ExpiresAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("timestamps mismatch: iat=%v exp=%v", got.IssuedAt, got.ExpiresAt)
	}
}

func TestCodecKeyRotationAndDomainSeparation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	oldKey := testSecret('1')
	newKey := testSecret('2')
	unknownKey := testSecret('3')

	oldCodec, err := NewCodec(oldKey, WithClock(func() time.Time { return now }), WithDefaultTTL(time.Hour))
	if err != nil {
		t.Fatalf("old NewCodec() error = %v", err)
	}
	tokFromOld, err := oldCodec.Sign(Claims{Subject: "admin_1", JTI: "jti-old"})
	if err != nil {
		t.Fatalf("old Sign() error = %v", err)
	}

	rotatedCodec, err := NewCodec(
		newKey,
		WithPreviousSecrets(oldKey),
		WithClock(func() time.Time { return now }),
		WithDefaultTTL(time.Hour),
	)
	if err != nil {
		t.Fatalf("rotated NewCodec() error = %v", err)
	}

	// Token signed with previous secret verifies cleanly.
	gotOld, err := rotatedCodec.Verify(tokFromOld)
	if err != nil || gotOld.JTI != "jti-old" {
		t.Fatalf("rotated Verify(old) = (%+v, %v), want jti-old", gotOld, err)
	}

	// Newly signed tokens use the new primary key and fail against oldCodec.
	tokFromNew, err := rotatedCodec.Sign(Claims{Subject: "admin_2", JTI: "jti-new"})
	if err != nil {
		t.Fatalf("rotated Sign() error = %v", err)
	}
	if _, err := rotatedCodec.Verify(tokFromNew); err != nil {
		t.Fatalf("rotated Verify(new) error = %v", err)
	}
	if _, err := oldCodec.Verify(tokFromNew); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("oldCodec.Verify(new) error = %v, want ErrInvalidToken", err)
	}

	// Different key or different domain rejects token.
	otherCodec, _ := NewCodec(unknownKey, WithClock(func() time.Time { return now }))
	if _, err := otherCodec.Verify(tokFromNew); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("otherCodec.Verify error = %v, want ErrInvalidToken", err)
	}
	otherDomain, _ := NewCodec(newKey, WithDomain("other.domain"), WithClock(func() time.Time { return now }))
	if _, err := otherDomain.Verify(tokFromNew); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("otherDomain.Verify error = %v, want ErrInvalidToken", err)
	}
}

func TestCodecExpirySkewIssuerAudienceAndTamper(t *testing.T) {
	t.Parallel()

	baseNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	curNow := baseNow
	codec, err := NewCodec(
		testSecret('s'),
		WithClock(func() time.Time { return curNow }),
		WithMaxClockSkew(30*time.Second),
		WithIssuer("iss-a"),
		WithAudience("aud-a"),
	)
	if err != nil {
		t.Fatalf("NewCodec() error = %v", err)
	}

	tok, err := codec.Sign(Claims{
		Subject:   "admin-1",
		Issuer:    "iss-a",
		Audience:  "aud-a",
		IssuedAt:  baseNow,
		ExpiresAt: baseNow.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}

	// Within future skew (20s before iat) -> valid.
	curNow = baseNow.Add(-20 * time.Second)
	if _, err := codec.Verify(tok); err != nil {
		t.Fatalf("Verify within future skew error = %v", err)
	}

	// Beyond future skew (31s before iat) -> ErrTokenNotYetValid.
	curNow = baseNow.Add(-31 * time.Second)
	if _, err := codec.Verify(tok); !errors.Is(err, ErrTokenNotYetValid) {
		t.Fatalf("Verify beyond future skew error = %v, want ErrTokenNotYetValid", err)
	}

	// Within expiry skew (29s after exp) -> valid.
	curNow = baseNow.Add(5*time.Minute + 29*time.Second)
	if _, err := codec.Verify(tok); err != nil {
		t.Fatalf("Verify within expiry skew error = %v", err)
	}

	// At exact exp + skew boundary -> ErrExpiredToken.
	curNow = baseNow.Add(5*time.Minute + 30*time.Second)
	if _, err := codec.Verify(tok); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("Verify expired error = %v, want ErrExpiredToken", err)
	}

	// Issuer / audience mismatch on Verify.
	curNow = baseNow
	wrongIss, _ := NewCodec(testSecret('s'), WithClock(func() time.Time { return curNow }), WithIssuer("iss-b"), WithAudience("aud-a"))
	if _, err := wrongIss.Verify(tok); !errors.Is(err, ErrIssuerMismatch) {
		t.Fatalf("Verify wrong issuer error = %v, want ErrIssuerMismatch", err)
	}
	wrongAud, _ := NewCodec(testSecret('s'), WithClock(func() time.Time { return curNow }), WithIssuer("iss-a"), WithAudience("aud-b"))
	if _, err := wrongAud.Verify(tok); !errors.Is(err, ErrAudienceMismatch) {
		t.Fatalf("Verify wrong audience error = %v, want ErrAudienceMismatch", err)
	}

	// Tampered payload or signature (flip byte 0 to a distinct base64url char
	// so random JTI/HMAC encodings never collide with the unmodified token).
	parts := strings.Split(tok, ".")
	flipFirst := func(s string) string {
		if s[0] == 'A' {
			return "B" + s[1:]
		}
		return "A" + s[1:]
	}
	tamperedPayload := flipFirst(parts[0]) + "." + parts[1]
	if _, err := codec.Verify(tamperedPayload); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered payload error = %v, want ErrInvalidToken", err)
	}
	tamperedSig := parts[0] + "." + flipFirst(parts[1])
	if _, err := codec.Verify(tamperedSig); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered sig error = %v, want ErrInvalidToken", err)
	}
}

func TestCodecSignAndVerifyEdgeCases(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	sec := testSecret('e')
	codec, err := NewCodec(sec, WithClock(func() time.Time { return now }), WithIssuer("iss"), WithAudience("aud"))
	if err != nil {
		t.Fatalf("NewCodec() error = %v", err)
	}

	// Invalid Sign inputs.
	badClaims := []struct {
		name    string
		claims  Claims
		wantErr error
	}{
		{name: "empty subject", claims: Claims{ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
		{name: "control char subject", claims: Claims{Subject: "a\nb", ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
		{name: "bidi char subject", claims: Claims{Subject: "a\u2066b", ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
		{name: "blank role", claims: Claims{Subject: "u1", Roles: []string{" "}, ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
		{name: "control char role", claims: Claims{Subject: "u1", Roles: []string{"adm\r"}, ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
		{name: "issuer mismatch", claims: Claims{Subject: "u1", Issuer: "other", ExpiresAt: now.Add(time.Minute)}, wantErr: ErrIssuerMismatch},
		{name: "audience mismatch", claims: Claims{Subject: "u1", Audience: "other", ExpiresAt: now.Add(time.Minute)}, wantErr: ErrAudienceMismatch},
		{name: "missing expiry without default TTL", claims: Claims{Subject: "u1"}, wantErr: ErrInvalidClaims},
		{name: "exp before iat", claims: Claims{Subject: "u1", IssuedAt: now, ExpiresAt: now}, wantErr: ErrInvalidClaims},
		{name: "non-positive iat", claims: Claims{Subject: "u1", IssuedAt: time.Unix(-10, 0).UTC(), ExpiresAt: now}, wantErr: ErrInvalidClaims},
		{name: "nbf not before exp", claims: Claims{Subject: "u1", IssuedAt: now, NotBefore: now.Add(time.Minute), ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
		{name: "non-positive nbf", claims: Claims{Subject: "u1", IssuedAt: now, NotBefore: time.Unix(-10, 0).UTC(), ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
		{name: "oversized token", claims: Claims{Subject: strings.Repeat("x", MaxTokenLength), ExpiresAt: now.Add(time.Minute)}, wantErr: ErrInvalidClaims},
	}
	for _, tc := range badClaims {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := codec.Sign(tc.claims); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Sign(%s) error = %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}

	// Entropy failure during auto JTI generation.
	failRandCodec, _ := NewCodec(sec, WithClock(func() time.Time { return now }), WithRandReader(failingReader{}))
	if _, err := failRandCodec.Sign(Claims{Subject: "u1", ExpiresAt: now.Add(time.Minute)}); err == nil {
		t.Fatalf("expected error on failing rand reader")
	}

	// Marshal failure path (isolated local instance).
	marshalFailCodec, _ := NewCodec(sec, WithClock(func() time.Time { return now }))
	marshalFailCodec.marshalFn = func(any) ([]byte, error) { return nil, errors.New("marshal boom") }
	if _, err := marshalFailCodec.Sign(Claims{Subject: "u1", JTI: "j1", ExpiresAt: now.Add(time.Minute)}); err == nil {
		t.Fatalf("expected error on failing marshalFn")
	}

	// Verify malformed token edge cases.
	badTokens := []string{
		"",
		strings.Repeat("a", MaxTokenLength+1),
		"abc\ndef." + strings.Repeat("A", 43),
		"nodot",
		"." + strings.Repeat("A", 43),
		"abc.",
		"abc.def.ghi",
		"abc.short",
		"abc." + strings.Repeat("!", 43),
	}
	for _, bad := range badTokens {
		if _, err := codec.Verify(bad); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("Verify(%q) error = %v, want ErrInvalidToken", bad, err)
		}
	}

	// Forge validly-signed tokens with malformed payload / invalid claims to verify authenticate-then-validate paths.
	signRawPayload := func(payloadB64 string) string {
		sig := computeDomainMAC(sec, DefaultDomain, "", payloadB64)
		return payloadB64 + "." + base64.RawURLEncoding.EncodeToString(sig[:])
	}
	forgedCases := []struct {
		name string
		raw  string
	}{
		{name: "bad base64 payload", raw: signRawPayload("!!!invalid-base64!!!")},
		{name: "bad json payload", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte("{not-json")))},
		{name: "missing subject", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"j1","sub":"","iat":1000,"exp":2000}`)))},
		{name: "untrimmed jti", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":" j1 ","sub":"u1","iat":1000,"exp":2000}`)))},
		{name: "untrimmed subject", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"j1","sub":" u1 ","iat":1000,"exp":2000}`)))},
		{name: "exp <= iat", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"j1","sub":"u1","iat":2000,"exp":1000}`)))},
		{name: "invalid nbf >= exp", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"j1","sub":"u1","iat":1000,"nbf":2000,"exp":2000}`)))},
		{name: "negative nbf", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"j1","sub":"u1","iat":1000,"nbf":-1,"exp":2000}`)))},
		{name: "control char email", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"j1","sub":"u1","email":"a\nb","iat":1000,"exp":2000}`)))},
		{name: "bad role", raw: signRawPayload(base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"j1","sub":"u1","roles":[""],"iat":1000,"exp":2000}`)))},
	}
	for _, fc := range forgedCases {
		t.Run(fc.name, func(t *testing.T) {
			if _, err := codec.Verify(fc.raw); !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("Verify(%s) error = %v, want ErrInvalidToken", fc.name, err)
			}
		})
	}

	// NotBefore (nbf) enforcement and zero-clock fail-closed.
	curNbfNow := now
	nbfCodec, err := NewCodec(sec, WithClock(func() time.Time { return curNbfNow }), WithMaxClockSkew(5*time.Second))
	if err != nil {
		t.Fatalf("nbf NewCodec error = %v", err)
	}
	if nbfCodec.HasPrefix("anything") {
		t.Fatalf("HasPrefix on prefixless codec must be false")
	}
	nbfTok, err := nbfCodec.Sign(Claims{
		Subject:   "u1",
		IssuedAt:  now,
		NotBefore: now.Add(2 * time.Minute),
		ExpiresAt: now.Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("Sign(nbf) error = %v", err)
	}
	if _, err := nbfCodec.Verify(nbfTok); !errors.Is(err, ErrTokenNotYetValid) {
		t.Fatalf("Verify before nbf error = %v, want ErrTokenNotYetValid", err)
	}
	curNbfNow = now.Add(2 * time.Minute)
	gotNbf, err := nbfCodec.Verify(nbfTok)
	if err != nil || !gotNbf.NotBefore.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("Verify at nbf = (%+v, %v)", gotNbf, err)
	}

	// Zero-time clock fails closed on both Sign and Verify.
	zeroClockCodec, _ := NewCodec(sec, WithClock(func() time.Time { return time.Time{} }), WithDefaultTTL(time.Minute))
	if _, err := zeroClockCodec.Sign(Claims{Subject: "u1"}); !errors.Is(err, ErrInvalidClaims) {
		t.Fatalf("zero clock Sign error = %v, want ErrInvalidClaims", err)
	}
	if _, err := zeroClockCodec.Verify(nbfTok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("zero clock Verify error = %v, want ErrInvalidToken", err)
	}

	// Verify codec without issuer/audience binding keeps provided issuer/audience.
	unbound, _ := NewCodec(sec, WithClock(func() time.Time { return now }))
	tokUnbound, err := unbound.Sign(Claims{Subject: "u1", Issuer: "custom-iss", Audience: "custom-aud", ExpiresAt: now.Add(time.Minute)})
	if err != nil {
		t.Fatalf("unbound Sign error = %v", err)
	}
	gotUnbound, err := unbound.Verify(tokUnbound)
	if err != nil || gotUnbound.Issuer != "custom-iss" || gotUnbound.Audience != "custom-aud" {
		t.Fatalf("unbound Verify = (%+v, %v)", gotUnbound, err)
	}

	// Nil and closed Codec fail closed.
	var nilCodec *Codec
	nilCodec.Close()
	if _, err := nilCodec.Sign(Claims{Subject: "u1", ExpiresAt: now.Add(time.Minute)}); !errors.Is(err, ErrCodecClosed) {
		t.Fatalf("nil Sign error = %v, want ErrCodecClosed", err)
	}
	if _, err := nilCodec.Verify("tok"); !errors.Is(err, ErrCodecClosed) {
		t.Fatalf("nil Verify error = %v, want ErrCodecClosed", err)
	}
	codec.Close()
	codec.Close() // idempotent
	if _, err := codec.Sign(Claims{Subject: "u1", ExpiresAt: now.Add(time.Minute)}); !errors.Is(err, ErrCodecClosed) {
		t.Fatalf("closed Sign error = %v, want ErrCodecClosed", err)
	}
	if _, err := codec.Verify("tok"); !errors.Is(err, ErrCodecClosed) {
		t.Fatalf("closed Verify error = %v, want ErrCodecClosed", err)
	}
}

func TestCodecConcurrentSignVerifyAndClose(t *testing.T) {
	t.Parallel()

	codec, err := NewCodec(testSecret('r'), WithPreviousSecrets(testSecret('p')), WithDefaultTTL(time.Hour))
	if err != nil {
		t.Fatalf("NewCodec() error = %v", err)
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range 25 {
				tok, err := codec.Sign(Claims{Subject: "user", Mode: "full"})
				if err == nil {
					_, _ = codec.Verify(tok)
				}
				if id == 15 {
					codec.Close()
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestDecodeEnvHashAndPasswordVerifiers(t *testing.T) {
	t.Parallel()

	bcryptHash, err := bcrypt.GenerateFromPassword([]byte("correct-horse-battery"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("GenerateFromPassword() error = %v", err)
	}
	encodedPadded, err := EncodeEnvHash(bcryptHash)
	if err != nil {
		t.Fatalf("EncodeEnvHash() error = %v", err)
	}
	encodedRaw := EnvHashBase64Prefix + base64.RawStdEncoding.EncodeToString(bcryptHash)

	// EncodeEnvHash error cases.
	for _, bad := range [][]byte{nil, {}, bytes.Repeat([]byte{'a'}, MaxEnvHashLength+1), []byte("bad\nval")} {
		if _, err := EncodeEnvHash(bad); !errors.Is(err, ErrInvalidEncodedHash) {
			t.Fatalf("EncodeEnvHash(%q) error = %v, want ErrInvalidEncodedHash", bad, err)
		}
	}

	// DecodeEnvHash valid cases (raw, padded b64:, unpadded raw b64:).
	for _, rawIn := range []string{string(bcryptHash), "  " + encodedPadded + "\n", encodedRaw} {
		dec, err := DecodeEnvHash(rawIn)
		if err != nil || !bytes.Equal(dec, bcryptHash) {
			t.Fatalf("DecodeEnvHash(%q) = (%q, %v), want %q", rawIn, dec, err, bcryptHash)
		}
	}

	// DecodeEnvHash invalid cases.
	overDecoded := EnvHashBase64Prefix + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{'a'}, MaxEnvHashLength+1))
	ctrlDecoded := EnvHashBase64Prefix + base64.StdEncoding.EncodeToString([]byte("abc\x00def"))
	badHashes := []string{
		"",
		"   ",
		strings.Repeat("x", MaxEnvHashLength+1),
		"raw\nhash",
		"b64:",
		"b64:   ",
		"b64:abc def",
		"b64:!!!not-base64!!!",
		"b64:====",
		overDecoded,
		ctrlDecoded,
	}
	for _, bad := range badHashes {
		if _, err := DecodeEnvHash(bad); !errors.Is(err, ErrInvalidEncodedHash) {
			t.Fatalf("DecodeEnvHash(%q) error = %v, want ErrInvalidEncodedHash", bad, err)
		}
	}

	// VerifyPassword errors & custom verifier.
	if err := VerifyPassword(encodedPadded, "pw", nil); !errors.Is(err, ErrNilVerifier) {
		t.Fatalf("nil verifier error = %v, want ErrNilVerifier", err)
	}
	if err := VerifyPassword("b64:!!!", "pw", func(_, _ []byte) error { return nil }); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("invalid hash error = %v, want ErrInvalidEncodedHash", err)
	}
	if err := VerifyPassword(encodedPadded, "", func(_, _ []byte) error { return nil }); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("empty password error = %v, want ErrPasswordMismatch", err)
	}

	// VerifyBcrypt success, mismatch, >72-byte password, malformed bcrypt hash, corrupt bcrypt payload.
	if err := VerifyBcrypt(encodedPadded, "correct-horse-battery"); err != nil {
		t.Fatalf("VerifyBcrypt valid error = %v", err)
	}
	if err := VerifyBcrypt(encodedRaw, "correct-horse-battery"); err != nil {
		t.Fatalf("VerifyBcrypt raw-b64 valid error = %v", err)
	}
	if err := VerifyBcrypt(string(bcryptHash), "wrong-password"); !errors.Is(err, ErrPasswordMismatch) || !errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		t.Fatalf("VerifyBcrypt mismatch error = %v", err)
	}
	over72 := strings.Repeat("a", 73)
	if err := VerifyBcrypt(string(bcryptHash), over72); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("VerifyBcrypt >72 byte password error = %v, want ErrPasswordMismatch", err)
	}
	if err := VerifyBcrypt("not-a-bcrypt-hash", "pw"); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("VerifyBcrypt malformed error = %v, want ErrInvalidEncodedHash", err)
	}
	corruptBcrypt := "$2a$04$" + strings.Repeat("!", 53)
	if err := VerifyBcrypt(corruptBcrypt, "pw"); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("VerifyBcrypt corrupt body error = %v, want ErrInvalidEncodedHash", err)
	}

	// VerifyCredentialBcrypt success, email mismatch, password mismatch, >72-byte password (no enumeration oracle), empty identity, invalid hash.
	if err := VerifyCredentialBcrypt("Admin@Example.com", encodedPadded, "  admin@example.com ", "correct-horse-battery"); err != nil {
		t.Fatalf("VerifyCredentialBcrypt valid error = %v", err)
	}
	if err := VerifyCredentialBcrypt("admin@example.com", encodedPadded, "other@example.com", "correct-horse-battery"); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("VerifyCredentialBcrypt email mismatch error = %v, want ErrPasswordMismatch", err)
	}
	if err := VerifyCredentialBcrypt("admin@example.com", encodedPadded, "admin@example.com", over72); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("VerifyCredentialBcrypt matching email + >72 byte pw error = %v, want ErrPasswordMismatch", err)
	}
	if err := VerifyCredentialBcrypt("admin@example.com", encodedPadded, "other@example.com", over72); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("VerifyCredentialBcrypt wrong email + >72 byte pw error = %v, want ErrPasswordMismatch", err)
	}
	if err := VerifyCredentialBcrypt("admin@example.com", encodedPadded, "admin@example.com", ""); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("VerifyCredentialBcrypt empty pw error = %v, want ErrPasswordMismatch", err)
	}
	if err := VerifyCredentialBcrypt("", encodedPadded, "admin@example.com", "correct-horse-battery"); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("VerifyCredentialBcrypt empty expected id error = %v, want ErrPasswordMismatch", err)
	}
	if err := VerifyCredentialBcrypt("admin@example.com", "b64:!!!", "admin@example.com", "pw"); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("VerifyCredentialBcrypt invalid encoded hash error = %v, want ErrInvalidEncodedHash", err)
	}
	if err := VerifyCredentialBcrypt("admin@example.com", "not-bcrypt", "other@example.com", "pw"); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("VerifyCredentialBcrypt malformed bcrypt hash error = %v, want ErrInvalidEncodedHash", err)
	}
	if err := VerifyCredentialBcrypt("admin@example.com", corruptBcrypt, "admin@example.com", "pw"); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("VerifyCredentialBcrypt corrupt bcrypt body error = %v, want ErrInvalidEncodedHash", err)
	}

	// VerifySHA256Hex success, b64-encoded success, mismatch, wrong length, invalid hex.
	sum := sha256.Sum256([]byte("api-key-value"))
	hexDigest := hex.EncodeToString(sum[:])
	b64Digest, _ := EncodeEnvHash([]byte(hexDigest))
	if err := VerifySHA256Hex(hexDigest, "api-key-value"); err != nil {
		t.Fatalf("VerifySHA256Hex valid error = %v", err)
	}
	if err := VerifySHA256Hex(b64Digest, "api-key-value"); err != nil {
		t.Fatalf("VerifySHA256Hex b64 valid error = %v", err)
	}
	if err := VerifySHA256Hex(hexDigest, "wrong"); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("VerifySHA256Hex mismatch error = %v, want ErrPasswordMismatch", err)
	}
	if err := VerifySHA256Hex("short", "api-key-value"); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("VerifySHA256Hex short error = %v, want ErrInvalidEncodedHash", err)
	}
	if err := VerifySHA256Hex(strings.Repeat("z", 64), "api-key-value"); !errors.Is(err, ErrInvalidEncodedHash) {
		t.Fatalf("VerifySHA256Hex bad hex error = %v, want ErrInvalidEncodedHash", err)
	}
}

func FuzzVerifyAndDecodeEnvHash(f *testing.F) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	codec, err := NewCodec(testSecret('f'), WithClock(func() time.Time { return now }), WithDefaultTTL(time.Hour))
	if err != nil {
		f.Fatal(err)
	}
	validTok, err := codec.Sign(Claims{Subject: "admin", Roles: []string{"ops"}})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(validTok, "b64:JDJhJDEyJGV4YW1wbGU=")
	f.Add("bad.token", "$2a$12$example")
	f.Add("", "b64:!!!")

	f.Fuzz(func(t *testing.T, token, envHash string) {
		claims, verifyErr := codec.Verify(token)
		if verifyErr == nil {
			if claims.Subject == "" || claims.JTI == "" || hasControlChar(claims.Subject) {
				t.Fatalf("verified invalid claims: %+v", claims)
			}
		}
		dec, decErr := DecodeEnvHash(envHash)
		if decErr == nil {
			if len(dec) == 0 || hasControlByte(dec) {
				t.Fatalf("decoded invalid env hash: %q", dec)
			}
			_, _ = json.Marshal(string(dec))
		}
	})
}

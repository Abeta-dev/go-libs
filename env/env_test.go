// SPDX-License-Identifier: MIT

package env_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abeta-dev/go-libs/env"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestString(t *testing.T) {
	_ = os.Setenv("TEST_STR", "custom")
	defer func() { _ = os.Unsetenv("TEST_STR") }()

	assert.Equal(t, "custom", env.String("TEST_STR", "default"))
	assert.Equal(t, "default", env.String("TEST_UNSET_KEY", "default"))
}

func TestInt(t *testing.T) {
	_ = os.Setenv("TEST_INT", "8080")
	_ = os.Setenv("TEST_BAD_INT", "notanumber")
	defer func() {
		_ = os.Unsetenv("TEST_INT")
		_ = os.Unsetenv("TEST_BAD_INT")
	}()

	assert.Equal(t, 8080, env.Int("TEST_INT", 3000))
	assert.Equal(t, 3000, env.Int("TEST_UNSET_INT", 3000))
	assert.Equal(t, 3000, env.Int("TEST_BAD_INT", 3000))
}

func TestBool(t *testing.T) {
	_ = os.Setenv("TEST_BOOL_TRUE", "true")
	_ = os.Setenv("TEST_BOOL_FALSE", "0")
	_ = os.Setenv("TEST_BAD_BOOL", "invalid")
	defer func() {
		_ = os.Unsetenv("TEST_BOOL_TRUE")
		_ = os.Unsetenv("TEST_BOOL_FALSE")
		_ = os.Unsetenv("TEST_BAD_BOOL")
	}()

	assert.True(t, env.Bool("TEST_BOOL_TRUE", false))
	assert.False(t, env.Bool("TEST_BOOL_FALSE", true))
	assert.True(t, env.Bool("TEST_BAD_BOOL", true))
	assert.True(t, env.Bool("TEST_UNSET_BOOL", true))
}

func TestDuration(t *testing.T) {
	_ = os.Setenv("TEST_DUR", "5s")
	_ = os.Setenv("TEST_BAD_DUR", "notaduration")
	defer func() {
		_ = os.Unsetenv("TEST_DUR")
		_ = os.Unsetenv("TEST_BAD_DUR")
	}()

	assert.Equal(t, 5*time.Second, env.Duration("TEST_DUR", time.Minute))
	assert.Equal(t, time.Minute, env.Duration("TEST_BAD_DUR", time.Minute))
	assert.Equal(t, time.Minute, env.Duration("TEST_UNSET_DUR", time.Minute))
}

func TestMustString(t *testing.T) {
	_ = os.Setenv("TEST_MUST_STR", "present")
	defer func() { _ = os.Unsetenv("TEST_MUST_STR") }()

	assert.Equal(t, "present", env.MustString("TEST_MUST_STR"))
	assert.Panics(t, func() { env.MustString("TEST_MUST_STR_MISSING") })
}

func TestMustInt(t *testing.T) {
	_ = os.Setenv("TEST_MUST_INT", "42")
	_ = os.Setenv("TEST_MUST_BAD_INT", "notanumber")
	defer func() {
		_ = os.Unsetenv("TEST_MUST_INT")
		_ = os.Unsetenv("TEST_MUST_BAD_INT")
	}()

	assert.Equal(t, 42, env.MustInt("TEST_MUST_INT"))
	assert.Panics(t, func() { env.MustInt("TEST_MUST_INT_MISSING") })
	assert.Panics(t, func() { env.MustInt("TEST_MUST_BAD_INT") })
}

func TestFloat64(t *testing.T) {
	t.Setenv("TEST_F64", " 0.85 ")
	t.Setenv("TEST_F64_BAD", "nope")
	t.Setenv("TEST_F64_NAN", "NaN")
	t.Setenv("TEST_F64_INF", "+Inf")

	assert.InDelta(t, 0.85, env.Float64("TEST_F64", 0.5), 1e-9)
	assert.InDelta(t, 0.5, env.Float64("TEST_F64_UNSET", 0.5), 1e-9)
	assert.InDelta(t, 0.5, env.Float64("TEST_F64_BAD", 0.5), 1e-9)
	assert.InDelta(t, 0.5, env.Float64("TEST_F64_NAN", 0.5), 1e-9)
	assert.InDelta(t, 0.5, env.Float64("TEST_F64_INF", 0.5), 1e-9)
}

func TestSlice(t *testing.T) {
	def := []string{"https://a.example", "https://b.example"}
	t.Setenv("TEST_SLICE", " https://x.example , , https://y.example ")
	t.Setenv("TEST_SLICE_PIPE", "one|two|three")
	t.Setenv("TEST_SLICE_EMPTY_ITEMS", " , , ")

	assert.Equal(t, []string{"https://x.example", "https://y.example"}, env.Slice("TEST_SLICE", "", def))
	assert.Equal(t, []string{"one", "two", "three"}, env.Slice("TEST_SLICE_PIPE", "|", def))

	gotDefault := env.Slice("TEST_SLICE_UNSET", ",", def)
	assert.Equal(t, def, gotDefault)
	gotDefault[0] = "mutated"
	assert.Equal(t, "https://a.example", def[0])

	assert.Equal(t, def, env.Slice("TEST_SLICE_EMPTY_ITEMS", ",", def))
}

type badEnvReader struct{}

func (badEnvReader) Read([]byte) (int, error) {
	return 0, errors.New("io fail")
}

func TestParseAndLoadDotEnv(t *testing.T) {
	raw := "\uFEFF# Header comment\n" +
		"\n" +
		"PLAIN=hello # inline comment\n" +
		"HASH_IN_VAL=abc#def\n" +
		"EMPTY=\n" +
		"export EXPORTED_KEY=exp_val\n" +
		"export\tTAB_EXPORT='single # literal' # trailing comment\n" +
		"DOUBLE=\"line1\\nline2\\r\\t\\\"quoted\\\"\\\\\\$end\" # comment\n" +
		"REGEX=\"^\\d+\\s+C:\\foo\"\n"

	parsed, err := env.ParseDotEnv(strings.NewReader(raw))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"PLAIN":        "hello",
		"HASH_IN_VAL":  "abc#def",
		"EMPTY":        "",
		"EXPORTED_KEY": "exp_val",
		"TAB_EXPORT":   "single # literal",
		"DOUBLE":       "line1\nline2\r\t\"quoted\"\\$end",
		"REGEX":        `^\d+\s+C:\foo`,
	}, parsed)

	// Nil reader fails closed instead of panicking.
	_, err = env.ParseDotEnv(nil)
	assert.True(t, errors.Is(err, env.ErrInvalidDotEnvLine))

	// Malformed lines, NUL bytes, and reader errors (errors must never echo raw secret content).
	badInputs := []string{
		"NO_EQUALS_SIGN\n",
		"=missing_key\n",
		"1BADKEY=val\n",
		"SECRET_TOKEN_SHOULD_NOT_LEAK-KEY=val\n",
		"BAD-KEY=val\n",
		"S='unterminated\n",
		"S='ok' junk\n",
		"D=\"unterminated\n",
		"D=\"ok\" junk\n",
		"NUL_VAL=abc\x00def\n",
	}
	for _, bad := range badInputs {
		_, err := env.ParseDotEnv(strings.NewReader(bad))
		assert.True(t, errors.Is(err, env.ErrInvalidDotEnvLine), "input=%q err=%v", bad, err)
		assert.NotContains(t, err.Error(), "SECRET_TOKEN_SHOULD_NOT_LEAK")
	}
	_, err = env.ParseDotEnv(badEnvReader{})
	assert.Error(t, err)

	// Total size limit enforced cleanly (exact boundary passes, +1 byte fails with ErrDotEnvTooLarge).
	env.SetMaxDotEnvBytesForTest(7)
	defer env.ResetMaxDotEnvBytesForTest()
	exactParsed, err := env.ParseDotEnv(strings.NewReader("A=12345"))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"A": "12345"}, exactParsed)
	_, err = env.ParseDotEnv(strings.NewReader("A=123456"))
	assert.True(t, errors.Is(err, env.ErrDotEnvTooLarge), "err=%v", err)
	env.ResetMaxDotEnvBytesForTest()

	// LoadDotEnv respects existing process env; LoadDotEnvOverload overwrites.
	dir := t.TempDir()
	dotEnvPath := filepath.Join(dir, ".env")
	require.NoError(t, os.WriteFile(dotEnvPath, []byte("DOTENV_KEEP=from_file\nDOTENV_NEW=fresh\n"), 0o600))

	t.Setenv("DOTENV_KEEP", "from_process")
	_ = os.Unsetenv("DOTENV_NEW")
	defer func() { _ = os.Unsetenv("DOTENV_NEW") }()

	require.NoError(t, env.LoadDotEnv(dotEnvPath))
	assert.Equal(t, "from_process", os.Getenv("DOTENV_KEEP"))
	assert.Equal(t, "fresh", os.Getenv("DOTENV_NEW"))

	require.NoError(t, env.LoadDotEnvOverload(dotEnvPath))
	assert.Equal(t, "from_file", os.Getenv("DOTENV_KEEP"))

	// Missing file and invalid syntax file errors.
	assert.Error(t, env.LoadDotEnv(filepath.Join(dir, "missing.env")))
	badPath := filepath.Join(dir, "bad.env")
	require.NoError(t, os.WriteFile(badPath, []byte("INVALID_LINE\n"), 0o600))
	assert.True(t, errors.Is(env.LoadDotEnv(badPath), env.ErrInvalidDotEnvLine))

	// os.Setenv failure branch.
	env.SetOSSetenvForTest(func(_, _ string) error { return errors.New("setenv fail") })
	defer env.ResetOSSetenvForTest()
	assert.Error(t, env.LoadDotEnvOverload(dotEnvPath))
}

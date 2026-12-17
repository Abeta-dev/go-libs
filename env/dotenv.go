// SPDX-License-Identifier: MIT

package env

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

const maxDotEnvLineBytes = 1 << 20

var (
	// ErrInvalidDotEnvLine is returned when a .env file contains malformed syntax.
	ErrInvalidDotEnvLine = errors.New("env: invalid dotenv syntax")
	// ErrDotEnvTooLarge is returned when a .env stream exceeds the maximum permitted byte size.
	ErrDotEnvTooLarge = errors.New("env: dotenv input exceeds maximum size")

	osSetenv            = os.Setenv
	maxDotEnvTotalBytes = int64(16 << 20)
)

// LoadDotEnv parses a .env file at path and sets each variable in the current
// process environment without overwriting variables that are already defined.
func LoadDotEnv(path string) error {
	return loadDotEnvFile(path, false)
}

// LoadDotEnvOverload parses a .env file at path and sets each variable in the
// current process environment, overwriting variables that are already defined.
func LoadDotEnvOverload(path string) error {
	return loadDotEnvFile(path, true)
}

func loadDotEnvFile(path string, overload bool) error {
	// #nosec G304 -- caller explicitly supplies the dotenv file path to load.
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	pairs, err := ParseDotEnv(f)
	if err != nil {
		return err
	}
	for _, k := range slices.Sorted(maps.Keys(pairs)) {
		if !overload {
			if _, exists := os.LookupEnv(k); exists {
				continue
			}
		}
		if err := osSetenv(k, pairs[k]); err != nil {
			return err
		}
	}
	return nil
}

type boundedDotEnvReader struct {
	r         io.Reader
	remaining int64
}

func (b *boundedDotEnvReader) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		var probe [1]byte
		n, err := b.r.Read(probe[:])
		if n > 0 {
			return 0, ErrDotEnvTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.r.Read(p)
	b.remaining -= int64(n)
	return n, err
}

// ParseDotEnv parses KEY=VALUE entries from r supporting blank lines, # comments,
// optional "export " prefixes, single-quoted literals, double-quoted escaped
// strings, and unquoted values with trailing inline comments.
func ParseDotEnv(r io.Reader) (map[string]string, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", ErrInvalidDotEnvLine)
	}
	scanner := bufio.NewScanner(&boundedDotEnvReader{
		r:         r,
		remaining: maxDotEnvTotalBytes,
	})
	scanner.Buffer(make([]byte, 0, 4096), maxDotEnvLineBytes)

	out := make(map[string]string)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, err := parseDotEnvLine(line, lineNo)
		if err != nil {
			return nil, err
		}
		out[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseDotEnvLine(line string, lineNo int) (key, val string, err error) {
	if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
		line = strings.TrimSpace(line[len("export"):])
	}
	rawKey, rawVal, ok := strings.Cut(line, "=")
	if !ok {
		return "", "", fmt.Errorf("%w at line %d: missing '='", ErrInvalidDotEnvLine, lineNo)
	}
	key = strings.TrimSpace(rawKey)
	if !isValidEnvKey(key) {
		return "", "", fmt.Errorf("%w at line %d: invalid key name", ErrInvalidDotEnvLine, lineNo)
	}
	val, err = parseDotEnvValue(strings.TrimSpace(rawVal), lineNo)
	if err != nil {
		return "", "", err
	}
	if strings.IndexByte(val, 0) >= 0 {
		return "", "", fmt.Errorf("%w at line %d: value contains NUL byte", ErrInvalidDotEnvLine, lineNo)
	}
	return key, val, nil
}

func isValidEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func parseDotEnvValue(raw string, lineNo int) (string, error) {
	if raw == "" {
		return "", nil
	}
	if raw[0] == '\'' {
		return parseSingleQuoted(raw[1:], lineNo)
	}
	if raw[0] == '"' {
		return parseDoubleQuoted(raw[1:], lineNo)
	}
	return stripInlineComment(raw), nil
}

func parseSingleQuoted(rest string, lineNo int) (string, error) {
	val, tail, ok := strings.Cut(rest, "'")
	if !ok {
		return "", fmt.Errorf("%w at line %d: unterminated single quote", ErrInvalidDotEnvLine, lineNo)
	}
	if err := validateQuotedTail(tail, lineNo); err != nil {
		return "", err
	}
	return val, nil
}

func parseDoubleQuoted(rest string, lineNo int) (string, error) {
	var b strings.Builder
	b.Grow(len(rest))
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c == '"' {
			if err := validateQuotedTail(rest[i+1:], lineNo); err != nil {
				return "", err
			}
			return b.String(), nil
		}
		if c == '\\' && i+1 < len(rest) {
			i++
			if unescaped, ok := unescapeDoubleQuoteChar(rest[i]); ok {
				b.WriteByte(unescaped)
			} else {
				b.WriteByte('\\')
				b.WriteByte(rest[i])
			}
			continue
		}
		b.WriteByte(c)
	}
	return "", fmt.Errorf("%w at line %d: unterminated double quote", ErrInvalidDotEnvLine, lineNo)
}

func unescapeDoubleQuoteChar(c byte) (byte, bool) {
	switch c {
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case '"', '\\', '$':
		return c, true
	default:
		return 0, false
	}
}

func validateQuotedTail(tail string, lineNo int) error {
	trimmed := strings.TrimSpace(tail)
	if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
		return fmt.Errorf("%w at line %d: unexpected trailing characters after quote", ErrInvalidDotEnvLine, lineNo)
	}
	return nil
}

func stripInlineComment(raw string) string {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && (i == 0 || raw[i-1] == ' ' || raw[i-1] == '\t') {
			return strings.TrimSpace(raw[:i])
		}
	}
	return strings.TrimSpace(raw)
}

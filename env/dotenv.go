// SPDX-License-Identifier: MIT

package env

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const maxDotEnvLineBytes = 1 << 20

// ErrInvalidDotEnvLine is returned when a .env file contains malformed syntax.
var ErrInvalidDotEnvLine = errors.New("env: invalid dotenv syntax")

var osSetenv = os.Setenv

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
	for k, v := range pairs {
		if !overload {
			if _, exists := os.LookupEnv(k); exists {
				continue
			}
		}
		if err := osSetenv(k, v); err != nil {
			return err
		}
	}
	return nil
}

// ParseDotEnv parses KEY=VALUE entries from r supporting blank lines, # comments,
// optional "export " prefixes, single-quoted literals, double-quoted escaped
// strings, and unquoted values with trailing inline comments.
func ParseDotEnv(r io.Reader) (map[string]string, error) {
	scanner := bufio.NewScanner(r)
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
		return "", "", fmt.Errorf("%w at line %d: invalid key %q", ErrInvalidDotEnvLine, lineNo, key)
	}
	val, err = parseDotEnvValue(strings.TrimSpace(rawVal), lineNo)
	if err != nil {
		return "", "", err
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
			b.WriteByte(unescapeDoubleQuoteChar(rest[i]))
			continue
		}
		b.WriteByte(c)
	}
	return "", fmt.Errorf("%w at line %d: unterminated double quote", ErrInvalidDotEnvLine, lineNo)
}

func unescapeDoubleQuoteChar(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	default:
		return c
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

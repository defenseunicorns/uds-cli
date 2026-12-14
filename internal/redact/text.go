// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package redact masks known sensitive values in diagnostic text.
package redact

import (
	"encoding/base64"
	"io"
	"strconv"
	"strings"
)

// Text masks non-empty values and their configured representations.
func Text(secrets []string) *TextMask {
	return textWithRules(secrets, appendGoEscaped, appendUppercase, appendBase64)
}

type textRule func(values []string, value string) []string

func textWithRules(secrets []string, rules ...textRule) *TextMask {
	var values []string
	seen := make(map[string]bool, len(secrets))
	for _, value := range secrets {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		values = append(values, value)
		for _, rule := range rules {
			values = rule(values, value)
		}
	}
	mask := &TextMask{byFirst: make(map[byte][]string)}
	for _, secret := range values {
		mask.byFirst[secret[0]] = append(mask.byFirst[secret[0]], secret)
	}
	return mask
}

// TextMask indexes sensitive values by their first byte.
type TextMask struct {
	byFirst map[byte][]string
}

// Replace masks each group of overlapping matches with ***.
func (m *TextMask) Replace(text string) string {
	if len(m.byFirst) == 0 {
		return text
	}
	var out strings.Builder
	end := 0
	// A second secret can start inside a match and extend beyond it.
	for i := range len(text) {
		for _, secret := range m.byFirst[text[i]] {
			if i+len(secret) <= end || !strings.HasPrefix(text[i:], secret) {
				continue
			}
			if i >= end {
				out.WriteString(text[end:i])
				out.WriteString("***")
			}
			end = i + len(secret)
		}
	}
	if end == 0 {
		return text
	}
	out.WriteString(text[end:])
	return out.String()
}

func appendGoEscaped(values []string, value string) []string {
	// Paths and other option values may be quoted in diagnostics.
	quoted := strconv.Quote(value)
	if escaped := quoted[1 : len(quoted)-1]; escaped != value {
		values = append(values, escaped)
	}
	return values
}

func appendUppercase(values []string, value string) []string {
	if upper := strings.ToUpper(value); upper != value {
		values = append(values, upper)
	}
	return values
}

func appendBase64(values []string, value string) []string {
	encoded := base64.StdEncoding.EncodeToString([]byte(value))
	start := len(values)
	values = append(values, encoded)
	if strings.ContainsAny(encoded, "+/") {
		values = append(values, base64.URLEncoding.EncodeToString([]byte(value)))
	}
	for _, padded := range values[start:] {
		if raw := strings.TrimRight(padded, "="); raw != padded {
			values = append(values, raw)
		}
	}
	return values
}

type textReplacer interface{ Replace(string) string }

// Writer masks matching text and reports the number of input bytes consumed.
func Writer(next io.Writer, replacer textReplacer) io.Writer { return writer{next, replacer} }

type writer struct {
	next     io.Writer
	replacer textReplacer
}

func (w writer) Write(p []byte) (int, error) {
	if _, err := io.WriteString(w.next, w.replacer.Replace(string(p))); err != nil {
		return 0, err
	}
	// io.Writer counts consumed input, even when redaction shortens the output.
	return len(p), nil
}

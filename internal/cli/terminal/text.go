// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package terminal

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// EscapeText makes untrusted text safe to display on a terminal. It preserves tabs
// and newlines. Apply it to content before adding terminal formatting.
func EscapeText(text string) string {
	var escaped strings.Builder
	start := 0
	for i := 0; i < len(text); {
		r, width := utf8.DecodeRuneInString(text[i:])
		end := i + width
		invalid := r == utf8.RuneError && width == 1
		control := r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r))
		if invalid || control {
			escaped.WriteString(text[start:i])
			quoted := strconv.Quote(text[i:end])
			escaped.WriteString(quoted[1 : len(quoted)-1])
			start = end
		}
		i = end
	}
	if start == 0 {
		return text
	}
	escaped.WriteString(text[start:])
	return escaped.String()
}

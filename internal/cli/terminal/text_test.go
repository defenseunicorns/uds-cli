// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package terminal

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEscapeText(t *testing.T) {
	assert.Equal(t, "café\t\"value\"\n", EscapeText("café\t\"value\"\n"))
	assert.Equal(t, "line"+`\r\a\b\x1b\x7f\u009b\u202e\xff`+"\nnext\tline", EscapeText("line\r\a\b\x1b\x7f\u009b\u202e\xff\nnext\tline"))
}

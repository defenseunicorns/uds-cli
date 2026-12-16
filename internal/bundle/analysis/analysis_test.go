// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package analysis

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const healthyBundle = `uds {
  bundle_api_version = "uds.dev/v1alpha1"
}
metadata {
  name = "lint-test"
}
package "app" {
  source = "oci://invalid.example.test/app:1.0.0"
  %s
}
`

func put(t *testing.T, root, name, text string) string {
	t.Helper()
	path := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func fixture(t *testing.T, extra string) string {
	t.Helper()
	root := t.TempDir()
	put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, extra))
	return root
}

func TestLintValuesTemplateSyntaxWithoutEvaluation(t *testing.T) {
	for _, tt := range []struct {
		name     string
		template string
		wantErr  bool
	}{
		{name: "plain values", template: "replicas: 2\n"},
		{name: "missing deployment variable", template: "hostname: {{ .vars.domain }}"},
		{name: "invalid YAML is allowed", template: "not: [yaml"},
		{name: "invalid template", template: "hostname: {{", wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := fixture(t, `values_files = ["values.yaml"]`)
			put(t, root, "values.yaml", tt.template)
			diagnostics, err := Lint(t.Context(), root, "")
			require.NoError(t, err)
			if !tt.wantErr {
				assert.Empty(t, diagnostics)
				return
			}
			require.Len(t, diagnostics, 1)
			assert.Equal(t, filepath.Join(root, "values.yaml"), diagnostics[0].Path)
			assert.Contains(t, diagnostics[0].Message, "invalid values template syntax")
			assert.Contains(t, diagnostics[0].Message, `package "app"`)
		})
	}
}

func TestLintParsesAdjacentDefaults(t *testing.T) {
	root := fixture(t, `values_files = ["values.yaml"]`)
	defaults := put(t, root, "defaults.uds.hcl", "first = true\nsecond = true\n")
	put(t, root, "config.uds.hcl", `this adjacent config is ignored`)
	put(t, root, "values.yaml", `hostname: {{ .vars.domain }}`)

	diagnostics, err := Lint(t.Context(), root, "")
	require.NoError(t, err)
	require.Len(t, diagnostics, 2)
	assert.Equal(t, defaults, diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, `argument named "first"`)
	assert.Equal(t, defaults, diagnostics[1].Path)
	assert.Contains(t, diagnostics[1].Message, `argument named "second"`)

	put(t, root, "defaults.uds.hcl", `variables = { domain = "default" }`)
	diagnostics, err = Lint(t.Context(), root, "")
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
}

func TestLintUsesResolvedArchitecture(t *testing.T) {
	root := fixture(t, `values_files = ["${sys.arch}.yaml"]`)
	put(t, root, "arm64.yaml", "valid: true")
	put(t, root, "amd64.yaml", "{{")

	diagnostics, err := Lint(t.Context(), root, "arm64")
	require.NoError(t, err)
	assert.Empty(t, diagnostics)

	diagnostics, err = Lint(t.Context(), root, "amd64")
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, filepath.Join(root, "amd64.yaml"), diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, "invalid values template syntax")
}

func TestLintSyntaxLocations(t *testing.T) {
	for _, name := range []string{"bundle.uds.hcl", "defaults.uds.hcl"} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t, "")
			path := put(t, root, name, "# Variables\nvariables = @\nother = @\n")

			diagnostics, err := Lint(t.Context(), root, "")
			require.NoError(t, err)
			require.NotEmpty(t, diagnostics)
			assert.Contains(t, diagnostics, Diagnostic{Path: path, Line: 2, Column: 13, Message: "Invalid character"})
			assert.Contains(t, diagnostics, Diagnostic{Path: path, Line: 3, Column: 9, Message: "Invalid character"})
		})
	}
}

func TestLintMissingFilesAndIndependentFailures(t *testing.T) {
	root := fixture(t, `values_files = ["missing.yaml", "bad.yaml", "other.yaml"]`)
	put(t, root, "defaults.uds.hcl", "variables = {}")
	put(t, root, "bad.yaml", `{{`)
	put(t, root, "other.yaml", `{{`)
	diagnostics, err := Lint(t.Context(), root, "")
	require.NoError(t, err)
	require.Len(t, diagnostics, 3)
	assert.Equal(t, filepath.Join(root, "bad.yaml"), diagnostics[0].Path)
	assert.Equal(t, filepath.Join(root, "bundle.uds.hcl"), diagnostics[1].Path)
	assert.Contains(t, diagnostics[1].Message, "missing.yaml")
	assert.Equal(t, filepath.Join(root, "other.yaml"), diagnostics[2].Path)
	again, err := Lint(t.Context(), root, "")
	require.NoError(t, err)
	assert.Equal(t, diagnostics, again)
}

func TestLintSourceAndDomainErrors(t *testing.T) {
	for _, tt := range []struct {
		name, content string
		wants         []string
	}{
		{"syntax", `package "app" {`, []string{"bundle.uds.hcl"}},
		{"bundle schema", strings.Replace(fmt.Sprintf(healthyBundle, ""), `bundle_api_version = "uds.dev/v1alpha1"`, "bundle_api_version = \"uds.dev/v1alpha1\"\n  first = true\n  second = true", 1), []string{`argument named "first"`, `argument named "second"`}},
		{"domain validation", strings.Replace(fmt.Sprintf(healthyBundle, ""), `name = "lint-test"`, `name = ""`, 1), []string{"metadata.name is required"}},
		{"evaluation", strings.Replace(fmt.Sprintf(healthyBundle, ""), `name = "lint-test"`, `name = local.missing`, 1), []string{"Unsupported attribute"}},
		{"invalid dependency expression", fmt.Sprintf(healthyBundle, `depends_on = ["base"]`), []string{"depends_on element must be a package reference (e.g., package.core_base)"}},
		{"invalid dependency list", fmt.Sprintf(healthyBundle, `depends_on = package.app`), []string{"must be a list of package references"}},
		{"unknown dependency", fmt.Sprintf(healthyBundle, `depends_on = [package.missing]`), []string{"unknown package"}},
		{"dependency cycle", fmt.Sprintf(healthyBundle, `depends_on = [package.other]`) + "\npackage \"other\" {\n source = \"oci://invalid.example.test/other:1\"\n depends_on = [package.app]\n}\n", []string{"cycle"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "bundle.uds.hcl", tt.content)
			diagnostics, err := Lint(t.Context(), root, "")
			require.NoError(t, err)
			require.NotEmpty(t, diagnostics)
			for _, want := range tt.wants {
				assert.Contains(t, fmt.Sprint(diagnostics), want)
			}
		})
	}
}

func TestLintNoRecursionAndInputFailures(t *testing.T) {
	root := t.TempDir()
	put(t, root, "nested/bundle.uds.hcl", fmt.Sprintf(healthyBundle, ""))
	_, err := Lint(t.Context(), root, "")
	require.ErrorIs(t, err, os.ErrNotExist)
	put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, ""))
	put(t, root, "nested/bundle.uds.hcl", "broken")
	diagnostics, err := Lint(t.Context(), root, "")
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
	for _, path := range []string{"", " ", put(t, root, "other.hcl", "")} {
		_, err := Lint(t.Context(), path, "")
		require.ErrorIs(t, err, ErrInvalidInput)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	diagnostics, err = Lint(ctx, root, "")
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, diagnostics)
}

func TestLintRedactsSensitivePaths(t *testing.T) {
	root := fixture(t, `values_files = [sensitive("missing-secret.yaml"), sensitive("./template-secret.yaml")]`)
	put(t, root, "template-secret.yaml", "{{")

	diagnostics, err := Lint(t.Context(), root, "")
	require.NoError(t, err)
	require.Len(t, diagnostics, 2)
	output := fmt.Sprint(diagnostics)
	assert.NotContains(t, output, "missing-secret.yaml")
	assert.NotContains(t, output, "template-secret.yaml")
	assert.Contains(t, output, "***")
	assert.Contains(t, output, "invalid values template syntax")
}

func TestLintPreservesSymlinkPathTraversal(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "actual")
	require.NoError(t, os.MkdirAll(filepath.Join(actual, "child"), 0o700))
	if err := os.Symlink(filepath.Join(actual, "child"), filepath.Join(root, "link")); err != nil {
		t.Skipf("cannot create directory symlink: %v", err)
	}
	put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, ""))
	put(t, actual, "bundle.uds.hcl", strings.Replace(fmt.Sprintf(healthyBundle, ""), `name = "lint-test"`, `name = ""`, 1))

	selected := filepath.Join(root, "link") + string(filepath.Separator) + ".." + string(filepath.Separator) + "bundle.uds.hcl"
	diagnostics, err := Lint(t.Context(), selected, "")
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, selected, diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, "metadata.name is required")
}

func TestDiagnosticUnicodePositions(t *testing.T) {
	text := "first\r\n\"é😀é\" + invalid"
	doc := document{path: "bundle.uds.hcl", text: []byte(text)}
	d := doc.at(&hcl.Pos{Byte: strings.Index(text, "invalid")}, "test")
	assert.Equal(t, 2, d.Line)
	assert.Equal(t, 10, d.Column)
	assert.Zero(t, doc.at(nil, "test").Line)
}

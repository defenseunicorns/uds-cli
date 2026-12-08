// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/defenseunicorns/uds-cli/internal/filesystem"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty/function"
)

func parseExpressionTestHCL(t *testing.T, src string) *hcl.File {
	t.Helper()

	hclFile, diags := hclsyntax.ParseConfig([]byte(src), "test.hcl", hcl.Pos{Line: 1, Column: 1})
	require.False(t, diags.HasErrors(), diags.Error())

	return hclFile
}

func TestDecodePackageDependsOnReportsPositionedErrors(t *testing.T) {
	for _, tt := range []struct{ name, expression, message string }{
		{"wrong root", "other.app", "invalid depends_on reference: must start with 'package'"},
		{"too many steps", "package.app.extra", "invalid depends_on reference: expected package.<name>"},
		{"indexed name", `package["app"]`, "invalid depends_on reference: expected package.<name>"},
		{"missing name", "package", "invalid depends_on reference: expected package.<name>"},
		{"string literal", `"app"`, "invalid HCL"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file := parseExpressionTestHCL(t, "# Dependencies\ndepends_on = ["+tt.expression+"]\n")
			_, err := decodePackageDependsOn(file.Body)

			require.ErrorIs(t, err, ErrInvalidPackageReference)
			var diagnostic *HCLDiagnosticError
			require.ErrorAs(t, err, &diagnostic)
			assert.Equal(t, 2, diagnostic.Line)
			assert.Equal(t, 15, diagnostic.Column)
			assert.Equal(t, len("# Dependencies\ndepends_on = ["), diagnostic.Byte)
			assert.Equal(t, tt.message, diagnostic.Message())
		})
	}
}

func TestExtractLocalsMultipleLocalsBlocks(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("from a"), filesystem.PrivateFileMode))

	hclFile := parseExpressionTestHCL(t, `
locals {
  name = file(local.path)
}
locals {
  path = "a.txt"
}
`)

	ctx, err := fileContext(hclFile, map[string]function.Function{
		"file": newFileFunction(dir),
	}, nil)
	require.NoError(t, err)

	locals := ctx.Variables["local"]
	assert.Equal(t, "from a", locals.GetAttr("name").AsString())
	assert.Equal(t, "a.txt", locals.GetAttr("path").AsString())

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed"), filesystem.PrivateFileMode))
	materialized, err := (evaluatedFile{file: hclFile, context: ctx}).materialize()
	require.NoError(t, err)
	assert.Contains(t, string(materialized), `name = "from a"`)
}

func TestExtractLocalsSupportsMultiLevelDependencyChain(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("from a"), filesystem.PrivateFileMode))

	hclFile := parseExpressionTestHCL(t, `
locals {
  name = file(local.path)
  path = local.dir
  dir = "${local.filename}.txt"
  filename = "a"
}
`)

	ctx, err := fileContext(hclFile, map[string]function.Function{
		"file": newFileFunction(dir),
	}, nil)
	require.NoError(t, err)

	locals := ctx.Variables["local"]
	assert.Equal(t, "from a", locals.GetAttr("name").AsString())
	assert.Equal(t, "a.txt", locals.GetAttr("path").AsString())
	assert.Equal(t, "a.txt", locals.GetAttr("dir").AsString())
	assert.Equal(t, "a", locals.GetAttr("filename").AsString())
}

func TestExtractLocalsIndexStyleReference(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("from a"), filesystem.PrivateFileMode))

	hclFile := parseExpressionTestHCL(t, `
locals {
  name = file(local["path"])
}
locals {
  path = "a.txt"
}
`)

	ctx, err := fileContext(hclFile, map[string]function.Function{
		"file": newFileFunction(dir),
	}, nil)
	require.NoError(t, err)

	locals := ctx.Variables["local"]
	assert.Equal(t, "from a", locals.GetAttr("name").AsString())
	assert.Equal(t, "a.txt", locals.GetAttr("path").AsString())
}

func TestExtractLocalsCatchesCircularDependencyChain(t *testing.T) {
	hclFile := parseExpressionTestHCL(t, `
locals {
  name = "${local.path}"
  path = "${local.name}"
}
`)

	_, err := fileContext(hclFile, nil, nil)

	var cyclicErr *CyclicLocalDependencyError
	require.ErrorAs(t, err, &cyclicErr)
	assert.Equal(t, []string{"name", "path", "name"}, cyclicErr.Cycle)
}

func TestExtractLocalsCatchesUndefinedLocal(t *testing.T) {
	hclFile := parseExpressionTestHCL(t, `
locals {
  name = local.missing
}
`)

	_, err := fileContext(hclFile, nil, nil)
	var undefinedErr *UndefinedLocalDependencyError
	require.ErrorAs(t, err, &undefinedErr)
	assert.Equal(t, "missing", undefinedErr.Name)
}

func TestExtractLocalsCatchesDuplicateLocalDefinitions(t *testing.T) {
	hclFile := parseExpressionTestHCL(t, `
locals {
  name = "first"
}

locals {
  name = "second"
}
`)

	_, err := fileContext(hclFile, nil, nil)

	var duplicateErr *DuplicateLocalError
	require.ErrorAs(t, err, &duplicateErr)
	assert.Equal(t, "name", duplicateErr.Name)
	assert.NotEqual(t, duplicateErr.Existing, duplicateErr.Duplicate)
}

func TestExtractLocalsFailedEvaluate(t *testing.T) {
	dir := t.TempDir()

	hclFile := parseExpressionTestHCL(t, `
locals {
  name = file(local.path)
}
locals {
  path = "a.txt"
}
`)

	_, err := fileContext(hclFile, map[string]function.Function{
		"file": newFileFunction(dir),
	}, nil)
	var evaluateErr *LocalEvaluationError
	require.ErrorAs(t, err, &evaluateErr)
	assert.Equal(t, "name", evaluateErr.Name)
}

// This behavior is intentional as it catches latent errors that may be reached with usage of reconfigure
func TestExtractLocalsCatchesUnevaluatedConditionalBranchError(t *testing.T) {
	hclFile := parseExpressionTestHCL(t, `
locals {
  enabled  = true
  value    = local.enabled ? "ok" : local.fallback
  fallback = local.value
}
`)

	_, err := fileContext(hclFile, nil, nil)

	var cyclicErr *CyclicLocalDependencyError
	require.ErrorAs(t, err, &cyclicErr)
	assert.Equal(t, []string{"value", "fallback", "value"}, cyclicErr.Cycle)
}

// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package analysis

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

func TestLintValuesTemplates(t *testing.T) {
	for _, tt := range []struct {
		name     string
		template string
		skip     bool
		want     string
	}{
		{name: "plain values", template: "replicas: 2\n"},
		{name: "missing variables fail by default", template: "hostname: {{ .vars.domain }}", want: "--skip-template-evaluation"},
		{name: "skip execution", template: "hostname: {{ .vars.domain }}", skip: true},
		{name: "skip still checks syntax", template: "hostname: {{", skip: true, want: "invalid values template syntax"},
		{name: "syntax checked by default", template: "{{ if }}", want: "invalid values template syntax"},
		{name: "named helper", template: "{{ define \"values\" }}helper{{ end }}\nmessage: {{ template \"values\" }}"},
		{name: "not YAML validation", template: "not: [yaml", skip: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := fixture(t, `values_files = ["values.yaml"]`)
			put(t, root, "values.yaml", tt.template)
			diagnostics, err := Lint(t.Context(), root, Options{Variables: []string{"unused=true"}, SkipTemplateEvaluation: tt.skip})
			require.NoError(t, err)
			if tt.want == "" {
				assert.Empty(t, diagnostics)
				return
			}
			require.Len(t, diagnostics, 1)
			assert.Equal(t, filepath.Join(root, "values.yaml"), diagnostics[0].Path)
			assert.Equal(t, 1, diagnostics[0].Line)
			assert.Contains(t, diagnostics[0].Message, tt.want)
			assert.Contains(t, diagnostics[0].Message, `package "app"`)
		})
	}
}

func TestLintValuesWithoutVariables(t *testing.T) {
	root := fixture(t, `values_files = ["values.yaml"]`)
	put(t, root, "values.yaml", `message: "literal {{ text }}"`)
	for _, skip := range []bool{false, true} {
		diagnostics, err := Lint(t.Context(), root, Options{SkipTemplateEvaluation: skip})
		require.NoError(t, err)
		assert.Empty(t, diagnostics)
	}
}

func TestLintTemplateExecutionPosition(t *testing.T) {
	root := fixture(t, `values_files = ["values.yaml"]`)
	put(t, root, "values.yaml", "key: value\nmessage: é{{ .vars.missing }}")
	diagnostics, err := Lint(t.Context(), root, Options{Variables: []string{"unused=true"}})
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, 2, diagnostics[0].Line)
	assert.Equal(t, 19, diagnostics[0].Column)
}

func TestLintUsesDefaultsAndExplicitConfig(t *testing.T) {
	root := fixture(t, `values_files = ["values.yaml"]`)
	put(t, root, "defaults.uds.hcl", `variables = { domain = "default", nested = { retained = "yes", changed = "default" } }`)
	put(t, root, "config.uds.hcl", `this is deliberately not valid config`)
	put(t, root, "values.yaml", `{{ if ne .vars.domain "default" }}{{ .vars.wrong }}{{ end }}{{ .vars.nested.retained }}`)
	diagnostics, err := Lint(t.Context(), root, Options{})
	require.NoError(t, err)
	assert.Empty(t, diagnostics, "unselected adjacent config must be ignored")

	configDir := t.TempDir()
	put(t, configDir, "domain.txt", "config")
	config := put(t, configDir, "dev.hcl", `variables = { domain = file("domain.txt"), nested = { changed = "config" } }`)
	put(t, root, "values.yaml", `{{ if ne .vars.domain "config" }}{{ .vars.wrong }}{{ end }}{{ .vars.nested.retained }}`)
	diagnostics, err = Lint(t.Context(), filepath.Join(root, "bundle.uds.hcl"), Options{ConfigPath: config})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)

	put(t, root, "values.yaml", `{{ if ne .vars.domain "cli" }}{{ .vars.wrong }}{{ end }}{{ .vars.nested.retained }}`)
	diagnostics, err = Lint(t.Context(), root, Options{ConfigPath: config, Variables: []string{"domain=cli"}})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)

	prod := put(t, configDir, "prod.hcl", `variables = { domain = "prod" }`)
	diagnostics, err = Lint(t.Context(), root, Options{ConfigPath: prod})
	require.NoError(t, err)
	require.Len(t, diagnostics, 1, "separate environments must not share variables")
	assert.Contains(t, diagnostics[0].Message, "evaluation failed")
}

func TestLintArchitecturePrecedence(t *testing.T) {
	root := fixture(t, `values_files = ["${sys.arch}.yaml"]`)
	config := put(t, root, "environment.hcl", "options {\n architecture = \"arm64\"\n}\nvariables = {}\n")
	put(t, root, "arm64.yaml", "valid: true")
	put(t, root, "amd64.yaml", "{{")
	diagnostics, err := Lint(t.Context(), root, Options{ConfigPath: config})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
	diagnostics, err = Lint(t.Context(), root, Options{ConfigPath: config, Architecture: "amd64"})
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, filepath.Join(root, "amd64.yaml"), diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, "invalid values template syntax")
}

func TestLintAppliesSetBeforeMergingDefaults(t *testing.T) {
	root := fixture(t, `values_files = ["values.yaml"]`)
	put(t, root, "defaults.uds.hcl", `variables = { app = { port = 8080 } }`)
	config := put(t, root, "config.uds.hcl", `variables = { app = "disabled" }`)
	put(t, root, "values.yaml", "port: {{ .vars.app.port }}\nhost: {{ .vars.app.host }}\n")

	diagnostics, err := Lint(t.Context(), root, Options{
		ConfigPath: config,
		Variables:  []string{`app={ host = "dev.example.test" }`},
	})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
}

func TestLintPreservesConfigArchitectureWhenVariablesAreInvalid(t *testing.T) {
	root := fixture(t, `values_files = ["${sys.arch}.yaml"]`)
	architecture := "amd64"
	if runtime.GOARCH == architecture {
		architecture = "arm64"
	}
	config := put(t, root, "config.uds.hcl", fmt.Sprintf("options { architecture = %q }\nvariables = null\n", architecture))
	put(t, root, architecture+".yaml", "valid: true")

	diagnostics, err := Lint(t.Context(), root, Options{ConfigPath: config})
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, config, diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, "variables")
}

func TestLintChecksBundleSyntaxWhenConfigArchitectureIsUnknown(t *testing.T) {
	root := fixture(t, `values_files = ["${sys.arch}.yaml"]`)
	config := put(t, root, "config.uds.hcl", "options { architecture = \"s390x\" }\nvariables = {\n")
	put(t, root, "s390x.yaml", "{{")

	diagnostics, err := Lint(t.Context(), root, Options{ConfigPath: config})
	require.NoError(t, err)
	require.NotEmpty(t, diagnostics)
	for _, d := range diagnostics {
		assert.Equal(t, config, d.Path)
	}

	diagnostics, err = Lint(t.Context(), root, Options{ConfigPath: config, Architecture: "s390x"})
	require.NoError(t, err)
	assert.Contains(t, diagnostics, Diagnostic{Path: filepath.Join(root, "s390x.yaml"), Line: 1, Message: "package \"app\": invalid values template syntax"})

	bundlePath := put(t, root, "bundle.uds.hcl", `package "app" {`)
	diagnostics, err = Lint(t.Context(), root, Options{ConfigPath: config})
	require.NoError(t, err)
	assert.Contains(t, diagnostics, Diagnostic{Path: bundlePath, Line: 1, Column: 15, Message: "Unclosed configuration block"})
}

func TestLintInvalidVariablesSuppressOnlyExecution(t *testing.T) {
	root := fixture(t, `values_files = ["missing-variable.yaml", "broken.yaml"]`)
	put(t, root, "defaults.uds.hcl", `variables = {`)
	put(t, root, "missing-variable.yaml", `{{ .vars.missing }}`)
	put(t, root, "broken.yaml", `{{`)
	diagnostics, err := Lint(t.Context(), root, Options{})
	require.NoError(t, err)
	var paths []string
	for _, d := range diagnostics {
		paths = append(paths, d.Path)
		assert.NotContains(t, d.Message, "evaluation failed")
	}
	assert.Contains(t, paths, filepath.Join(root, "defaults.uds.hcl"))
	assert.Contains(t, paths, filepath.Join(root, "broken.yaml"))
	assert.NotContains(t, paths, filepath.Join(root, "missing-variable.yaml"))
}

func TestLintSyntaxLocations(t *testing.T) {
	for _, name := range []string{"bundle.uds.hcl", "defaults.uds.hcl", "config.uds.hcl"} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t, "")
			path := put(t, root, name, "# Variables\nvariables = @\nother = @\n")
			var opts Options
			if name == "config.uds.hcl" {
				opts.ConfigPath = path
			}

			diagnostics, err := Lint(t.Context(), root, opts)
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
	diagnostics, err := Lint(t.Context(), root, Options{SkipTemplateEvaluation: true})
	require.NoError(t, err)
	require.Len(t, diagnostics, 3)
	assert.Equal(t, filepath.Join(root, "bad.yaml"), diagnostics[0].Path)
	assert.Equal(t, filepath.Join(root, "bundle.uds.hcl"), diagnostics[1].Path)
	assert.Positive(t, diagnostics[1].Line)
	assert.Positive(t, diagnostics[1].Column)
	assert.Contains(t, diagnostics[1].Message, "missing.yaml")
	assert.Equal(t, filepath.Join(root, "other.yaml"), diagnostics[2].Path)
	again, err := Lint(t.Context(), root, Options{SkipTemplateEvaluation: true})
	require.NoError(t, err)
	assert.Equal(t, diagnostics, again)
}

func TestLintValuesLocationWithDuplicatePackageLabels(t *testing.T) {
	root := t.TempDir()
	put(t, root, "present.yaml", "key: value")
	put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, `values_files = ["present.yaml"]`)+`package "app" {
  source = "./app.tar.zst"
  values_files = ["missing.yaml"]
}
`)

	diagnostics, err := Lint(t.Context(), root, Options{})
	require.NoError(t, err)
	require.Len(t, diagnostics, 2)
	assert.Contains(t, diagnostics[0].Message, "duplicate package")
	assert.Contains(t, diagnostics[1].Message, "missing.yaml")
	assert.Equal(t, 13, diagnostics[1].Line)
}

func TestLintTrustedExternalFiles(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "bundle")
	put(t, workspace, "name.txt", "external-name")
	shared := put(t, workspace, "shared.yaml", `{{ .vars.missing }}`)
	put(t, root, "bundle.uds.hcl", strings.Replace(fmt.Sprintf(healthyBundle, `values_files = ["../shared.yaml"]`), `name = "lint-test"`, `name = file("../name.txt")`, 1))
	link := filepath.Join(root, "linked.yaml")
	require.NoError(t, os.Symlink(filepath.Join(workspace, "shared.yaml"), link))
	diagnostics, err := Lint(t.Context(), root, Options{Variables: []string{"unused=true"}})
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, shared, diagnostics[0].Path)
	put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, `values_files = ["linked.yaml"]`))
	diagnostics, err = Lint(t.Context(), root, Options{SkipTemplateEvaluation: true})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
}

func TestLintUsesSourceValuesPathRules(t *testing.T) {
	root := fixture(t, "")
	target := t.TempDir()
	child := filepath.Join(target, "child")
	require.NoError(t, os.Mkdir(child, 0o700))
	require.NoError(t, os.Symlink(child, filepath.Join(root, "link")))
	put(t, root, "values.yaml", "decoy: true")
	put(t, target, "values.yaml", "{{ if }}")
	put(t, root, "defaults.uds.hcl", "variables = {}")
	relative := strings.Join([]string{"link", "..", "values.yaml"}, string(os.PathSeparator))

	for _, path := range []string{relative, "absent" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "values.yaml"} {
		put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, fmt.Sprintf("values_files = [%q]", path)))
		diagnostics, err := Lint(t.Context(), root, Options{})
		require.NoError(t, err)
		assert.Empty(t, diagnostics)
	}

	absolute := root + string(os.PathSeparator) + relative
	put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, fmt.Sprintf("values_files = [%q]", absolute)))
	diagnostics, err := Lint(t.Context(), root, Options{})
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, absolute, diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, "invalid values template syntax")
}

func TestLintSourceAndDomainErrors(t *testing.T) {
	for _, tt := range []struct{ name, content, want string }{
		{"syntax", `package "app" {`, "bundle.uds.hcl"},
		{"empty", "", "bundle.uds.hcl"},
		{"domain", strings.Replace(fmt.Sprintf(healthyBundle, ""), `name = "lint-test"`, `name = ""`, 1), "metadata.name is required"},
		{"missing source", strings.Replace(fmt.Sprintf(healthyBundle, ""), `source = "oci://invalid.example.test/app:1.0.0"`, "", 1), `argument "source" is required`},
		{"undefined local", strings.Replace(fmt.Sprintf(healthyBundle, ""), `name = "lint-test"`, `name = local.missing`, 1), "Unsupported attribute"},
		{"cyclic locals", fmt.Sprintf(healthyBundle, "") + "\nlocals {\n first = local.second\n second = local.first\n}\n", "cyclic local dependency"},
		{"invalid dependency reference", fmt.Sprintf(healthyBundle, `depends_on = [other.app]`), "must start with 'package'"},
		{"invalid dependency list", fmt.Sprintf(healthyBundle, `depends_on = package.app`), "must be a list of package references"},
		{"unknown dependency", fmt.Sprintf(healthyBundle, `depends_on = [package.missing]`), "unknown package"},
		{"cycle", fmt.Sprintf(healthyBundle, `depends_on = [package.other]`) + "\npackage \"other\" {\n source = \"oci://invalid.example.test/other:1\"\n depends_on = [package.app]\n}\n", "cycle"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "bundle.uds.hcl", tt.content)
			diagnostics, err := Lint(t.Context(), root, Options{})
			require.NoError(t, err)
			require.NotEmpty(t, diagnostics)
			assert.Contains(t, fmt.Sprint(diagnostics), tt.want)
			if tt.name == "invalid dependency reference" {
				assert.Equal(t, 9, diagnostics[0].Line)
				assert.Positive(t, diagnostics[0].Column)
			}
		})
	}
}

// TestLintDependencyReferenceUnicodePosition prevents off-by-one columns when
// converting HCL's grapheme positions to lint's Unicode code-point positions.
func TestLintDependencyReferenceUnicodePosition(t *testing.T) {
	root := fixture(t, "depends_on = [/* é😀é */ other.app]")
	diagnostics, err := Lint(t.Context(), root, Options{})
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	assert.Equal(t, 9, diagnostics[0].Line)
	assert.Equal(t, 28, diagnostics[0].Column)
	assert.Equal(t, "invalid depends_on reference: must start with 'package'", diagnostics[0].Message)
}

func TestLintNoRecursionAndInputFailures(t *testing.T) {
	root := t.TempDir()
	put(t, root, "nested/bundle.uds.hcl", fmt.Sprintf(healthyBundle, ""))
	_, err := Lint(t.Context(), root, Options{})
	require.ErrorIs(t, err, os.ErrNotExist)
	put(t, root, "bundle.uds.hcl", fmt.Sprintf(healthyBundle, ""))
	put(t, root, "nested/bundle.uds.hcl", "broken")
	diagnostics, err := Lint(t.Context(), root, Options{})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
	for _, path := range []string{"", " ", put(t, root, "other.hcl", "")} {
		_, err := Lint(t.Context(), path, Options{})
		require.ErrorIs(t, err, ErrInvalidInput)
	}
	_, err = Lint(t.Context(), root, Options{ConfigPath: filepath.Join(root, "absent.hcl")})
	require.ErrorIs(t, err, os.ErrNotExist)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	diagnostics, err = Lint(ctx, root, Options{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, diagnostics)
}

func TestLintDoesNotLeakEvaluatedValues(t *testing.T) {
	secret := strings.Repeat("test-sensitive-value", 3)
	root := fixture(t, `values_files = ["values.yaml"]`)
	put(t, root, "values.yaml", `{{ call .vars.secret }}`)
	put(t, root, "defaults.uds.hcl", `variables = { secret = "`+secret+`" }`)
	diagnostics, err := Lint(t.Context(), root, Options{})
	require.NoError(t, err)
	require.NotEmpty(t, diagnostics)
	assert.NotContains(t, fmt.Sprint(diagnostics), secret)

	config := put(t, root, "selected.hcl", `options { concurrency = file("secret.txt") }`)
	put(t, root, "secret.txt", secret)
	diagnostics, err = Lint(t.Context(), root, Options{ConfigPath: config})
	require.NoError(t, err)
	require.NotEmpty(t, diagnostics)
	assert.NotContains(t, fmt.Sprint(diagnostics), secret)
	_, err = Lint(t.Context(), root, Options{Variables: []string{secret}})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secret)
}

func TestLintRedactsSensitiveInputs(t *testing.T) {
	for _, tt := range []struct {
		name, values, defaults, config, architecture, hidden string
		set                                                  []string
	}{
		{
			name:   "bundle expression",
			values: `sensitive("bundle-secret.yaml")`,
			hidden: "bundle-secret.yaml",
		},
		{
			name:     "defaults mark survives set override",
			values:   `"override-secret.yaml"`,
			defaults: `variables = { path = sensitive("default-secret.yaml") }`,
			set:      []string{"path=override-secret.yaml"},
			hidden:   "override-secret.yaml",
		},
		{
			name:   "config mark survives set override",
			values: `"override-secret.yaml"`,
			config: `variables = { path = sensitive("config-secret.yaml") }`,
			set:    []string{"path=override-secret.yaml"},
			hidden: "override-secret.yaml",
		},
		{
			name:   "sensitive set value",
			values: `"set-secret.yaml"`,
			set:    []string{`path=sensitive("set-secret.yaml")`},
			hidden: "set-secret.yaml",
		},
		{
			name:         "architecture mark survives flag override",
			values:       `"${sys.arch}.yaml"`,
			config:       `options { architecture = sensitive("private-architecture") }`,
			architecture: "override-architecture",
			hidden:       "override-architecture",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := fixture(t, "values_files = ["+tt.values+"]")
			if tt.defaults != "" {
				put(t, root, "defaults.uds.hcl", tt.defaults)
			}
			opts := Options{Variables: tt.set, Architecture: tt.architecture}
			if tt.config != "" {
				opts.ConfigPath = put(t, root, "selected.hcl", tt.config)
			}
			diagnostics, err := Lint(t.Context(), root, opts)
			require.NoError(t, err)
			require.Len(t, diagnostics, 1)
			assert.NotContains(t, fmt.Sprint(diagnostics), tt.hidden)
			assert.Contains(t, diagnostics[0].Message, "***")
			assert.Positive(t, diagnostics[0].Line)
		})
	}
}

func TestLintRedactsInvocationErrors(t *testing.T) {
	root := fixture(t, "")
	_, err := Lint(t.Context(), root, Options{
		Variables:  []string{`token=sensitive("private-config-name")`},
		ConfigPath: filepath.Join(root, "private-config-name.hcl"),
	})
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.NotContains(t, err.Error(), "private-config-name")
	assert.Contains(t, err.Error(), "***")
}

func TestDiagnosticUnicodePositions(t *testing.T) {
	text := "first\r\n\"é😀é\" + invalid"
	doc := document{path: "bundle.uds.hcl", text: []byte(text)}
	d := doc.at(&hcl.Pos{Byte: strings.Index(text, "invalid")}, "test")
	assert.Equal(t, 2, d.Line)
	assert.Equal(t, 10, d.Column)
	assert.Zero(t, doc.at(nil, "test").Line)
}

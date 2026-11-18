// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

func TestRenderChecksShapeBeforeEvaluatingExpressions(t *testing.T) {
	var calls int
	ctx := &hcl.EvalContext{Functions: map[string]function.Function{
		"file": function.New(&function.Spec{
			Params: []function.Parameter{{Name: "path", Type: cty.String}},
			Type:   function.StaticReturnType(cty.String),
			Impl: func(_ []cty.Value, _ cty.Type) (cty.Value, error) {
				calls++
				return cty.StringVal("info"), nil
			},
		}),
	}}
	const prefix = "variables = { value = file(\"x\") }\n"
	const options = "options { log_level = file(\"x\") }\n"
	for _, tc := range []struct{ name, src, wantErr string }{
		{"valid", "options {\nzarf_init { registry_secret = file(\"x\") }\n}", ""},
		{"options", options + "options {}", "duplicate options block"},
		{"zarf_init", "options {\nlog_level = file(\"x\")\nzarf_init {}\nzarf_init {}\n}", "duplicate zarf_init block"},
		{"signature", options + "signature_verification {}\nsignature_verification {}", "duplicate signature_verification block"},
		{"label", options + "signature_verification \"extra\" {}", "invalid HCL"},
		{"keyless", options + "signature_verification {\nkeyless {}\nkeyless {}\n}", "duplicate keyless block"},
		{"unknown nested attribute", options + "signature_verification {\nkeyless { extra = true }\n}", "Unsupported argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = 0
			file, diags := hclsyntax.ParseConfig([]byte(prefix+tc.src), "config", hcl.InitialPos)
			require.False(t, diags.HasErrors(), diags.Error())
			out, err := renderConfig(file, ctx, false)
			if tc.wantErr != "" {
				require.ErrorIs(t, err, ErrDecodeConfig)
				require.ErrorContains(t, err, tc.wantErr)
				assert.Zero(t, calls)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 2, calls)
			assert.NotContains(t, string(out), "file(")
			again, err := renderConfig(file, ctx, false)
			require.NoError(t, err)
			assert.Equal(t, out, again)
			assert.Equal(t, 4, calls, "render must not replace expressions in the source AST")
		})
	}
	for _, index := range []string{
		`{ x = 1 }[1e2000]`, // RelativeTraversalExpr
		`x[1e2000]`,         // ScopeTraversalExpr
		`[{ x = 1 }][*][1e2000]`,
		`[{ x = 1 }].*.1e2000`,
		`{ x = 1 }[(1e2000)]`, // IndexExpr
	} {
		t.Run(index, func(t *testing.T) {
			calls = 0
			src := prefix + `options { architecture = true ? "ok" : ` + index + ` }`
			file, diags := hclsyntax.ParseConfig([]byte(src), "config", hcl.InitialPos)
			require.False(t, diags.HasErrors(), diags.Error())
			_, err := renderConfig(file, ctx, false)
			require.ErrorIs(t, err, ErrEvaluateHCLExpression)
			require.ErrorContains(t, err, "number exceeds render limits")
			assert.Zero(t, calls)
		})
	}
}

func TestRenderRejectsLargeOptionBeforeSerialization(t *testing.T) {
	for _, src := range []string{
		"options { concurrency = 1e100000000 }",
		"options { architecture = 1e1000000 }",
		`options { architecture = "${1e1000000}" }`,
		"options { architecture = 1e1000 * 1e1000 }",
		"options { architecture = sensitive(1e1000 * 1e1000) }",
		"options { architecture = true ? \"ok\" : 1e1000000 }",
		"variables = { x = 1e-1000000 }",
		"variables = { x = [{ y = 1e-1000000 }] }",
	} {
		t.Run(src, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.uds.hcl")
			require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
			_, err := RenderBundleConfigFile(path, false)
			require.ErrorContains(t, err, "number exceeds render limits")
			require.ErrorIs(t, err, ErrEvaluateHCLExpression)
			var diag *HCLDiagnosticError
			require.ErrorAs(t, err, &diag)
			assert.Equal(t, 1, diag.Line)
			assert.Positive(t, diag.Column)
			assert.Less(t, len(err.Error()), 4096)
		})
	}
}

func TestRenderScientificNumbersPreservePrecision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.uds.hcl")
	src := `variables = { values = [1e-500, -1.2345678901234567890123456789e100, -0] }`
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	out, err := RenderBundleConfigFile(path, false)
	require.NoError(t, err)
	input, diags := hclsyntax.ParseConfig([]byte(src), path, hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())
	output, diags := hclsyntax.ParseConfig(out, path, hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())
	want, diags := input.Body.(*hclsyntax.Body).Attributes["variables"].Expr.Value(nil)
	require.False(t, diags.HasErrors(), diags.Error())
	got, diags := output.Body.(*hclsyntax.Body).Attributes["variables"].Expr.Value(nil)
	require.False(t, diags.HasErrors(), diags.Error())
	assert.True(t, want.RawEquals(got))
	assert.True(t, got.GetAttr("values").Index(cty.NumberIntVal(2)).AsBigFloat().Signbit())
}

func TestRenderLoopIndexNumbersPreservePrecisionAndCoercion(t *testing.T) {
	// Tuple indices are 64-bit cty numbers. Keep every operand at that
	// precision to reproduce the shorter decimal and the float64 tie.
	index := func(i int) string {
		return fmt.Sprintf("[for i, v in [%s] : i][%d]", strings.Repeat("0,", i+1), i)
	}
	third := index(1) + " / " + index(3)
	denominator := strings.Join(slices.Repeat([]string{index(2)}, 53), " * ")
	midpoint := index(1) + " + " + index(11) + " / (" + denominator + ")"
	src := fmt.Sprintf("variables = { third = sensitive(%s), midpoint = %s }\noptions { architecture = sensitive(%s) }\n",
		third, midpoint, third)
	path := filepath.Join(t.TempDir(), "config.uds.hcl")
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	parser := &HCLParser{}
	before, err := parser.ParseBundleConfig(t.Context(), path)
	require.NoError(t, err)
	number, ok := before.Variables["midpoint"].(float64)
	require.True(t, ok)
	assert.Equal(t, math.Float64bits(0x1.0000000000006p+0), math.Float64bits(number))

	out, err := RenderBundleConfigFile(path, true)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, out, 0o600))
	after, err := parser.ParseBundleConfig(t.Context(), path)
	require.NoError(t, err)
	assert.Equal(t, before.Variables, after.Variables)
	assert.Equal(t, before.Options.Architecture, after.Options.Architecture)
	assert.Equal(t, before.SensitiveOptions, after.SensitiveOptions)

	evaluate := func(src []byte) cty.Value {
		t.Helper()
		file, diags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
		require.False(t, diags.HasErrors(), diags.Error())
		value, diags := file.Body.(*hclsyntax.Body).Attributes["variables"].Expr.Value(&hcl.EvalContext{Functions: hclFunctions("", nil)})
		require.False(t, diags.HasErrors(), diags.Error())
		return value
	}
	want, got := evaluate([]byte(src)), evaluate(out)
	// cty.RawEquals compares numbers by their shortest decimal spelling.
	// Compare stored binary values directly across the precision change.
	for _, name := range []string{"third", "midpoint"} {
		w, wantMarks := want.GetAttr(name).Unmark()
		g, gotMarks := got.GetAttr(name).Unmark()
		assert.Zero(t, w.AsBigFloat().Cmp(g.AsBigFloat()), name)
		assert.Equal(t, wantMarks, gotMarks, name)
	}
}

func TestRenderRejectsNumberWithoutExactLiteral(t *testing.T) {
	// This value fits the render bounds but needs 513 significant bits.
	one := big.NewInt(1)
	odd := new(big.Int).Add(new(big.Int).Lsh(one, 512), one)
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{
		"wide": cty.NumberVal(new(big.Float).SetInt(odd)),
	}}
	file, diags := hclsyntax.ParseConfig([]byte(`variables = { wide = wide }`), "config", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())
	_, err := renderConfig(file, ctx, false)
	require.ErrorIs(t, err, ErrEvaluateHCLExpression)
	require.ErrorContains(t, err, "number cannot be rendered exactly as an HCL literal")
}

func TestRenderErrorsRedactEvaluatedData(t *testing.T) {
	for _, tc := range []struct {
		name, secret, src, category string
		wantErr                     error
		col                         int // Nonzero for typed HCL diagnostics.
	}{
		{"nested file path", "sensitive-file-path", `variables = { x = file(file("secret")) }`, "evaluate variables", ErrEvaluateVariables, 19},
		{"option conversion", "not-a-bool", `options { plain_http = file("secret") }`, "decode config", ErrDecodeConfig, 24},
		{"concurrency", "87654321", `options { concurrency = file("secret") }`, "concurrency", ErrInvalidConcurrency, 0},
		{"object key", "sensitive-object-key", `variables = { (file("secret")) = null }`, "invalid variables", ErrInvalidVariables, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.uds.hcl")
			require.NoError(t, os.WriteFile(filepath.Join(dir, "secret"), []byte(tc.secret), 0o600))
			require.NoError(t, os.WriteFile(path, []byte(tc.src), 0o600))
			_, err := RenderBundleConfigFile(path, false)
			require.ErrorIs(t, err, tc.wantErr)
			assert.NotContains(t, err.Error(), tc.secret)
			assert.Contains(t, err.Error(), tc.category)
			if tc.col == 0 {
				assert.Contains(t, err.Error(), "config.uds.hcl:1,")
			} else {
				var diag *HCLDiagnosticError
				require.ErrorAs(t, err, &diag)
				assert.Equal(t, 1, diag.Line)
				assert.Equal(t, tc.col, diag.Column)
				assert.NotContains(t, diag.Error(), tc.secret)
			}
		})
	}
}

func TestRenderValidationDoesNotDiscloseFileContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.uds.hcl")
	secret := "sensitive-render-test-value"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secret"), []byte(secret), 0o600))
	for _, option := range []string{"log_level", "tmp_dir"} {
		t.Run(option, func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, []byte("options { "+option+" = file(\"secret\") }"), 0o600))
			_, err := RenderBundleConfigFile(path, false)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), secret)
		})
	}
}

func TestRenderRejectsInvalidZarfInitOptions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.uds.hcl")
	src := `options {
  zarf_init {
    registry_port = file("port")
  }
}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "port"), []byte("65536"), 0o600))
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	_, err := RenderBundleConfigFile(path, false)
	require.ErrorIs(t, err, ErrInvalidZarfInitOptions)
	require.ErrorContains(t, err, "registry_port must be between 0 and 65535")
	assert.NotContains(t, err.Error(), "65536")
}

func TestRenderZarfInitTLSValidationDoesNotDiscloseCertificateContents(t *testing.T) {
	const canary = "private.example.invalid"
	files, err := pki.GeneratePKI(canary)
	require.NoError(t, err)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ca"), files.CA, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cert"), files.Cert, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "key"), files.Key, 0o600))
	require.NoError(t, os.WriteFile(path, []byte(`options {
  concurrency = 1
  zarf_init {
    agent_tls_ca   = file("ca")
    agent_tls_cert = file("cert")
    agent_tls_key  = file("key")
  }
}`), 0o600))

	cfg, err := (&HCLParser{}).ParseBundleConfig(t.Context(), path)
	require.NoError(t, err)
	require.ErrorContains(t, ValidateConfig(cfg), canary, "x509 diagnostics include the certificate's DNS names")
	_, err = RenderBundleConfigFile(path, false)
	require.ErrorIs(t, err, ErrInvalidZarfInitOptions)
	require.ErrorIs(t, err, ErrInvalidAgentTLS)
	assert.NotContains(t, err.Error(), canary)
}

func TestRenderStrictWithoutChangingParserCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.uds.hcl")
	require.NoError(t, os.WriteFile(path, []byte("unknown = true"), 0o600))
	_, err := (&HCLParser{}).ParseBundleConfig(context.Background(), path)
	require.NoError(t, err)
	_, err = RenderBundleConfigFile(path, false)
	require.ErrorIs(t, err, ErrDecodeConfig)
	var diag *HCLDiagnosticError
	require.ErrorAs(t, err, &diag)
}

func TestRenderBundleConfigRejectsMapVariables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.uds.hcl")
	require.NoError(t, os.WriteFile(path, []byte(`variables = { x = true ? { a = 1 } : { b = 2 } }`), 0o600))
	_, err := (&HCLParser{}).ParseBundleConfig(context.Background(), path)
	require.ErrorIs(t, err, ErrConvertVariables)
	require.NotErrorIs(t, err, ErrUnsupportedVariableType)
	_, err = RenderBundleConfigFile(path, false)
	require.ErrorIs(t, err, ErrUnsupportedVariableType)
}

func TestRenderBundleConfigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "value.txt"), []byte("${literal} %{directive}\n"), 0o600))
	src := `variables = {
  content = file("value.txt")
  list = [for n in [1, 2] : n * 2]
  precise = 123456789012345678901234567890
}
options {
  plain_http = false
  concurrency = 0
  log_level = true ? "info" : "debug"
  zarf_init {
    registry_mode = "nodeport"
  }
}
signature_verification {
  keyless {
    certificate_identity = "id"
    certificate_oidc_issuer = "issuer"
  }
}
`
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	rendered, err := RenderBundleConfigFile(path, false)
	require.NoError(t, err)
	assert.NotContains(t, string(rendered), "file(")
	assert.NotContains(t, string(rendered), "for n")
	assert.Contains(t, string(rendered), "$${literal} %%{directive}")
	require.NoError(t, os.Remove(filepath.Join(dir, "value.txt")))
	file, diags := hclsyntax.ParseConfig(rendered, "rendered", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())
	body := file.Body.(*hclsyntax.Body)
	blocks := make(map[string]*hclsyntax.Body)
	for _, block := range body.Blocks {
		blocks[block.Type] = block.Body
	}
	require.Contains(t, blocks, "options")
	options := blocks["options"]
	assert.Len(t, options.Attributes, 3)
	assert.Equal(t, cty.False, options.Attributes["plain_http"].Expr.(*hclsyntax.LiteralValueExpr).Val)
	assert.True(t, options.Attributes["concurrency"].Expr.(*hclsyntax.LiteralValueExpr).Val.RawEquals(cty.Zero))
	require.Len(t, options.Blocks, 1)
	assert.Equal(t, "zarf_init", options.Blocks[0].Type)
	assert.Len(t, options.Blocks[0].Body.Attributes, 1)
	mode, diags := options.Blocks[0].Body.Attributes["registry_mode"].Expr.Value(nil)
	require.False(t, diags.HasErrors(), diags.Error())
	assert.Equal(t, cty.StringVal("nodeport"), mode)
	value, diags := body.Attributes["variables"].Expr.Value(nil)
	require.False(t, diags.HasErrors(), diags.Error())
	assert.Equal(t, "${literal} %{directive}\n", value.GetAttr("content").AsString())
	precise, err := cty.ParseNumberVal("123456789012345678901234567890")
	require.NoError(t, err)
	assert.True(t, value.GetAttr("precise").RawEquals(precise))
}

func TestRenderBundleConfigChecksEvaluatedMarks(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		marked    bool
	}{
		{"marked option", `options { log_level = sensitive("debug") }`, true},
		{"unmarked string", `variables = { value = "sensitive(\"literal\")" }`, false},
		{"propagated mark", `variables = { value = true ? "plain" : sensitive("unused") }`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.uds.hcl")
			require.NoError(t, os.WriteFile(path, []byte(tc.src), 0o600))
			out, err := RenderBundleConfigFile(path, false)
			if tc.marked {
				require.ErrorIs(t, err, ErrSensitiveConfigOutput)
				require.Nil(t, out)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, out)
		})
	}
}

func TestRenderBundleConfigPreservesSensitivity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "value.txt"), []byte("test-value"), 0o600))
	src := `variables = { nested = { token = sensitive(file("value.txt")) }, plain = true }
options { log_level = sensitive("debug") }
signature_verification { public_key = sensitive(file("value.txt")) }
`
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	rendered, err := RenderBundleConfigFile(path, true)
	require.NoError(t, err)
	assert.NotContains(t, string(rendered), "file(")
	require.NoError(t, os.Remove(filepath.Join(dir, "value.txt")))
	require.NoError(t, os.WriteFile(path, rendered, 0o600))
	cfg, err := (&HCLParser{}).ParseBundleConfig(t.Context(), path)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"nested": true}, cfg.SensitiveVariables)
	assert.Equal(t, Variables{"nested": Variables{"token": "test-value"}, "plain": true}, cfg.Variables)
	assert.Equal(t, map[string]bool{"log_level": true}, cfg.SensitiveOptions)
	assert.Equal(t, "debug", cfg.Options.LogLevel)
	assert.Equal(t, "test-value", cfg.SignatureVerification.PublicKey)
	assert.Contains(t, string(rendered), `sensitive("test-value")`)
}

func TestRenderBundleConfigValidation(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{name: "empty"},
		{name: "empty variables", src: "variables = {}"},
		{name: "empty options", src: "options {}"},
		{name: "zero concurrency", src: "options { concurrency = 0 }"},
		{name: "coerced concurrency", src: "options { concurrency = \"2\" }"},
		{name: "invalid concurrency", src: "options { concurrency = -1 }", want: "concurrency"},
		{name: "invalid log level", src: "options { log_level = \"invalid\" }", want: "level"},
		{name: "unknown attribute", src: "extra = true", want: "Unsupported argument"},
		{name: "unknown block", src: "extra {}", want: "Unsupported block type"},
		{name: "unknown option", src: "options { extra = true }", want: "decode config"},
		{name: "unknown keyless attribute", src: "signature_verification {\n keyless {\n extra = true\n }\n}", want: "decode config"},
		{name: "unknown nested block", src: "signature_verification {\n keyless {\n extra {}\n }\n}", want: "decode config"},
		{name: "invalid variables", src: "variables = { x = null }", want: "invalid variables"},
		{name: "invalid expression", src: "variables = { x = file(\"missing\") }", want: "evaluate variables"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.uds.hcl")
			require.NoError(t, os.WriteFile(path, []byte(tt.src), 0o600))
			out, err := RenderBundleConfigFile(path, false)
			if tt.want != "" {
				require.ErrorContains(t, err, tt.want)
				return
			}
			require.NoError(t, err)
			if tt.name == "empty" {
				assert.NotContains(t, string(out), "variables")
			}
			if tt.name == "empty variables" {
				assert.Contains(t, string(out), "variables = {}")
			}
			if tt.name == "empty options" {
				assert.NotContains(t, string(out), "concurrency")
			}
			if tt.name == "coerced concurrency" {
				assert.Contains(t, string(out), "concurrency = 2")
			}
		})
	}
}

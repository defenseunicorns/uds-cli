// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

// hclwrite and gohcl's number-to-string coercion use fixed-point formatting.
// Limit both exponent and precision before either can expand an evaluated
// number. 4096 binary digits allow ordinary scientific values while bounding
// the size of each rendered numeric scalar.
const maxRenderNumberBits = 4096

// RenderBundleConfigFile evaluates a file-backed config into standalone HCL.
// Only explicitly present attributes and blocks are emitted. The result does
// not depend on the original source files or operation defaults. Marked values
// require includeSensitive.
func RenderBundleConfigFile(path string, includeSensitive bool) ([]byte, error) {
	if path == "" {
		return nil, EmptyParameterError{Name: "path"}
	}
	file, err := readBundleConfig(path)
	if err != nil {
		return nil, err
	}
	return renderConfig(file, &hcl.EvalContext{Functions: hclFunctions(filepath.Dir(path), nil)}, includeSensitive)
}

func renderConfig(file *hcl.File, ctx *hcl.EvalContext, includeSensitive bool) ([]byte, error) {
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, ErrUnexpectedHCLBody
	}
	path := body.Range().Filename
	if diags := gohcl.DecodeBody(renderConfigBody{Body: body, isConfigRoot: true}, nil, &UDSBundleConfig{}); diags.HasErrors() {
		// gohcl visits sibling block types in map order. Keep the first
		// reported shape error deterministic regardless of that order.
		slices.SortStableFunc(diags, func(a, b *hcl.Diagnostic) int {
			var startA, startB int
			if a.Subject != nil {
				startA = a.Subject.Start.Byte
			}
			if b.Subject != nil {
				startB = b.Subject.Start.Byte
			}
			return cmp.Compare(startA, startB)
		})
		return nil, renderHCLDiagnostic(ErrDecodeConfig, path, diags)
	}
	// HCL may convert a numeric literal to a string inside an expression before
	// Value returns. Reject extreme literals even in unselected branches; without
	// this conservative check such conversions can expand before our value check.
	var excessiveLiteral *hcl.Range
	_ = hclsyntax.VisitAll(body, func(node hclsyntax.Node) hcl.Diagnostics {
		if excessiveLiteral == nil {
			excessiveLiteral = excessiveNumberRange(node)
		}
		return nil
	})
	if excessiveLiteral != nil {
		return nil, renderNumberError(*excessiveLiteral, "number exceeds render limits")
	}

	values := make(map[hcl.Range]cty.Value)
	if err := evaluateRenderBody(body, ctx, values); err != nil {
		return nil, err
	}
	if !includeSensitive {
		for _, value := range values {
			if value.HasMarkDeep(sensitiveMark) {
				return nil, ErrSensitiveConfigOutput
			}
		}
	}
	// Keep the source and evaluated HCL: UDSBundleConfig loses explicit field
	// presence, exact variable number precision, and sensitivity mark placement.
	cfg, err := decodeBundleConfig(&hcl.File{Body: renderConfigBody{Body: body, values: values}}, nil, path, nil)
	if err != nil {
		if attr := body.Attributes[configVariablesName]; attr != nil {
			var conversion *variableConversionError
			switch {
			case errors.As(err, &conversion):
				return nil, fmt.Errorf("invalid variables at %s: %w: %w", attr.Expr.Range(), ErrConvertVariables, conversion.cause)
			case errors.Is(err, ErrInvalidVariables):
				return nil, fmt.Errorf("%w at %s: expected an object", ErrInvalidVariables, attr.Expr.Range())
			}
		}
		return nil, err
	}
	if cfg.Options != nil {
		optionLocation := func(name string) string {
			for _, block := range body.Blocks {
				if block.Type == "options" && block.Body.Attributes[name] != nil {
					return " at " + block.Body.Attributes[name].Expr.Range().String()
				}
			}
			return ""
		}
		// Zero is the unresolved default, not an invalid explicit option.
		if cfg.Options.Concurrency != 0 {
			if err := validateConcurrency(cfg.Options.Concurrency); err != nil {
				return nil, fmt.Errorf("invalid concurrency%s: %w", optionLocation("concurrency"), ErrInvalidConcurrency)
			}
		}
		// Validation errors from these functions can contain evaluated file data.
		if err := validateLogLevel(cfg.Options.LogLevel); err != nil {
			return nil, fmt.Errorf("invalid log level%s", optionLocation("log_level"))
		}
		if err := validateTmpDir(cfg.Options.TmpDir); err != nil {
			return nil, fmt.Errorf("invalid tmp_dir%s: %w", optionLocation("tmp_dir"), ErrInvalidTemporaryDirectory)
		}
		if err := validateZarfInitOptions(cfg.Options.ZarfInit); err != nil {
			if errors.Is(err, ErrInvalidAgentTLS) {
				// Certificate validation errors can include evaluated data.
				return nil, fmt.Errorf("invalid zarf_init agent TLS options: %w: %w", ErrInvalidZarfInitOptions, ErrInvalidAgentTLS)
			}
			// Other init validation errors name only fields and their constraints.
			return nil, err
		}
	}
	// Encode structured fields directly from the decoded config so the output
	// uses the same types and coercions as deployment.
	out := hclwrite.NewEmptyFile()
	gohcl.EncodeIntoBody(cfg, out.Body())
	retainRenderFields(out.Body(), body, values)
	if attr := body.Attributes[configVariablesName]; attr != nil {
		r := attr.Expr.Range()
		var inexact bool
		tokens := valueTokensWithNumber(values[r], func(number cty.Value) hclwrite.Tokens {
			tokens := exactNumberTokens(number)
			inexact = inexact || tokens == nil
			return tokens
		})
		if inexact {
			return nil, renderNumberError(r, "number cannot be rendered exactly as an HCL literal")
		}
		out.Body().SetAttributeRaw(configVariablesName, tokens)
	}
	return out.Bytes(), nil
}

// Evaluate once; the decoder and writer share the same marked values.
func evaluateRenderBody(body *hclsyntax.Body, ctx *hcl.EvalContext, values map[hcl.Range]cty.Value) error {
	for _, name := range slices.Sorted(maps.Keys(body.Attributes)) {
		attr := body.Attributes[name]
		value, diags := attr.Expr.Value(ctx)
		r := attr.Expr.Range()
		category := ErrDecodeConfig
		if name == configVariablesName {
			category = ErrEvaluateVariables
		}
		if diags.HasErrors() {
			return renderHCLDiagnostic(category, r.Filename, diags)
		}
		if !renderNumberWithinLimits(value) {
			return renderNumberError(r, "number exceeds render limits")
		}
		if !value.IsWhollyKnown() {
			return fmt.Errorf("unknown value at %s: %w", r, ErrEvaluateHCLExpression)
		}
		values[r] = value
	}
	for _, block := range body.Blocks {
		if err := evaluateRenderBody(block.Body, ctx, values); err != nil {
			return err
		}
	}
	return nil
}

// renderConfigBody gives gohcl only shape information on the first pass and
// only cached expressions (including in the remain body) on the second.
type renderConfigBody struct {
	hcl.Body
	values       map[hcl.Range]cty.Value
	isConfigRoot bool
}

func (b renderConfigBody) Content(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Diagnostics) {
	content, diags := b.Body.Content(schema)
	if diags.HasErrors() {
		return nil, diags
	}
	b.prepare(content)
	return content, diags
}

func (b renderConfigBody) PartialContent(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Body, hcl.Diagnostics) {
	if b.values != nil {
		content, remain, diags := b.Body.PartialContent(schema)
		b.prepare(content)
		return content, renderConfigBody{Body: remain, values: b.values}, diags
	}
	// The config root's remain field allows extra content during normal
	// parsing. Accept only the separately decoded variables attribute here.
	if b.isConfigRoot {
		strict := *schema
		strict.Attributes = append(slices.Clone(schema.Attributes), hcl.AttributeSchema{Name: configVariablesName})
		schema = &strict
	}
	content, diags := b.Content(schema)
	return content, hcl.EmptyBody(), diags
}

func (b renderConfigBody) prepare(content *hcl.BodyContent) {
	if content == nil {
		return
	}
	content.Attributes = b.prepareAttributes(content.Attributes)
	for _, block := range content.Blocks {
		block.Body = renderConfigBody{Body: block.Body, values: b.values}
	}
}

func (b renderConfigBody) JustAttributes() (hcl.Attributes, hcl.Diagnostics) {
	attrs, diags := b.Body.JustAttributes()
	return b.prepareAttributes(attrs), diags
}

func (b renderConfigBody) prepareAttributes(attrs hcl.Attributes) hcl.Attributes {
	if b.values == nil {
		return nil
	}
	for _, attr := range attrs {
		r := attr.Expr.Range()
		attr.Expr = hcl.StaticExpr(b.values[r], r)
	}
	return attrs
}

func renderHCLDiagnostic(category error, path string, diags hcl.Diagnostics) error {
	diagnostic := NewHCLDiagnosticError(diags)
	if diagnostic.reason == "invalid HCL" {
		for _, d := range diags {
			if d.Severity != hcl.DiagError {
				continue
			}
			switch d.Summary {
			case "Unsupported argument", "Unsupported block type", "Extraneous label", "Missing required label":
				diagnostic.reason = d.Summary
			default:
				// gohcl builds duplicate-block summaries from schema names.
				if name, ok := strings.CutPrefix(d.Summary, "Duplicate "); ok && strings.HasSuffix(name, " block") {
					diagnostic.reason = "duplicate " + name
				}
			}
			break
		}
	}
	return fmt.Errorf("%w from %q: %w", category, path, diagnostic)
}

func renderNumberError(r hcl.Range, reason string) error {
	diagnostic := &HCLDiagnosticError{Line: r.Start.Line, Column: r.Start.Column, reason: reason}
	return fmt.Errorf("%w from %q: %w", ErrEvaluateHCLExpression, r.Filename, diagnostic)
}

func excessiveNumberRange(node hclsyntax.Node) *hcl.Range {
	switch node := node.(type) {
	case *hclsyntax.LiteralValueExpr:
		if !renderNumberWithinLimits(node.Val) {
			return node.Range().Ptr()
		}
	case *hclsyntax.ScopeTraversalExpr:
		return excessiveIndexRange(node.Traversal)
	case *hclsyntax.RelativeTraversalExpr:
		return excessiveIndexRange(node.Traversal)
	}
	// IndexExpr keys and SplatExpr's Each expression are child nodes.
	return nil
}

func excessiveIndexRange(traversal hcl.Traversal) *hcl.Range {
	// Native HCL represents both splat syntaxes as SplatExpr, not TraverseSplat.
	for _, step := range traversal {
		if index, ok := step.(hcl.TraverseIndex); ok && !renderNumberWithinLimits(index.Key) {
			return index.SrcRange.Ptr()
		}
	}
	return nil
}

// Check every nested number before decoding can coerce it or output can expand it.
func renderNumberWithinLimits(value cty.Value) bool {
	value, _ = value.Unmark()
	if !value.IsKnown() || value.IsNull() {
		return true
	}
	ty := value.Type()
	if ty == cty.Number {
		n := value.AsBigFloat()
		exp := n.MantExp(nil)
		return !n.IsInf() && n.Prec() <= maxRenderNumberBits && exp >= -maxRenderNumberBits && exp <= maxRenderNumberBits
	}
	if ty.IsObjectType() || ty.IsTupleType() || ty.IsListType() || ty.IsSetType() || ty.IsMapType() {
		it := value.ElementIterator()
		for it.Next() {
			_, child := it.Element()
			if !renderNumberWithinLimits(child) {
				return false
			}
		}
	}
	return true
}

// gohcl emits zero values for absent scalar fields and omits absent blocks.
// Remove those extra fields and restore the marks stripped during decoding.
func retainRenderFields(out *hclwrite.Body, body *hclsyntax.Body, values map[hcl.Range]cty.Value) {
	for name, attr := range out.Attributes() {
		source := body.Attributes[name]
		if source == nil {
			out.RemoveAttribute(name)
		} else if value := values[source.Expr.Range()]; value.HasMark(sensitiveMark) {
			out.SetAttributeRaw(name, markValueTokens(value, attr.Expr().BuildTokens(nil)))
		}
	}
	// Each supported block is a singleton.
	for _, block := range body.Blocks {
		encoded := out.FirstMatchingBlock(block.Type, block.Labels)
		retainRenderFields(encoded.Body(), block.Body, values)
	}
}

// HCL parses numeric literals with 512 bits, regardless of the precision used
// to evaluate the original expression. Format at that precision and verify
// the stored binary value, not cty equality (which compares decimal spellings).
func exactNumberTokens(number cty.Value) hclwrite.Tokens {
	const literalPrecision = 512
	n := number.AsBigFloat()
	if n.MinPrec() > literalPrecision {
		return nil
	}
	widened := cty.NumberVal(new(big.Float).SetPrec(literalPrecision).Set(n))
	tokens := hclwrite.TokensForValue(widened)
	parsed, err := cty.ParseNumberVal(string(tokens.Bytes()))
	if err != nil {
		return nil
	}
	p := parsed.AsBigFloat()
	if n.Cmp(p) != 0 || n.Signbit() != p.Signbit() {
		return nil
	}
	return tokens
}

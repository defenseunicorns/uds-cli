// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"bytes"
	"fmt"
	"reflect"
	"strconv"

	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// A malformed expression may not have a complete AST. Recognize the call in tokens
// so its argument never falls back to an unmarked literal or an HCL diagnostic.
func hasSensitiveCallTokens(src []byte) bool {
	if !bytes.Contains(src, []byte("sensitive")) {
		return false
	}
	tokens, _ := hclsyntax.LexExpression(src, "", hcl.InitialPos)
	pending := false
	for _, token := range tokens {
		if token.Type == hclsyntax.TokenComment || token.Type == hclsyntax.TokenNewline {
			continue
		}
		if pending && token.Type == hclsyntax.TokenOParen {
			return true
		}
		pending = token.Type == hclsyntax.TokenIdent && string(token.Bytes) == "sensitive"
	}
	return false
}

// recordSensitive registers scalar leaves of a marked value, including derived expressions.
func recordSensitive(scope *redact.Scope, value cty.Value) {
	if scope == nil {
		return
	}
	value, _ = value.UnmarkDeep()
	var values []string
	for _, leaf := range cty.DeepValues(value) {
		if leaf.IsKnown() && !leaf.IsNull() && leaf.Type().IsPrimitiveType() {
			if text, err := convert.Convert(leaf, cty.String); err == nil {
				values = append(values, text.AsString())
			}
		}
	}
	scope.Add(values...)
}

// decodeStructured adapts only attributes consumed by gohcl. Free-form variables
// and static dependency traversals in a remain body keep their original expressions.
func decodeStructured(file *hcl.File, ctx *hcl.EvalContext, target any, scope *redact.Scope, onMark func(block, name string)) hcl.Diagnostics {
	return gohcl.DecodeBody(decodingBody{Body: file.Body, scope: scope, onMark: onMark}, ctx, target)
}

type decodingBody struct {
	hcl.Body
	block  string
	scope  *redact.Scope
	onMark func(block, name string)
}

func (b decodingBody) Content(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Diagnostics) {
	content, diags := b.Body.Content(schema)
	b.prepare(content)
	return content, diags
}

func (b decodingBody) PartialContent(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Body, hcl.Diagnostics) {
	content, remain, diags := b.Body.PartialContent(schema)
	b.prepare(content)
	return content, remain, diags
}

func (b decodingBody) JustAttributes() (hcl.Attributes, hcl.Diagnostics) {
	attrs, diags := b.Body.JustAttributes()
	b.prepareAttributes(attrs)
	return attrs, diags
}

func (b decodingBody) prepare(content *hcl.BodyContent) {
	if content == nil {
		return
	}
	b.prepareAttributes(content.Attributes)
	for _, block := range content.Blocks {
		block.Body = decodingBody{block.Body, block.Type, b.scope, b.onMark}
	}
}

func (b decodingBody) prepareAttributes(attrs hcl.Attributes) {
	for _, attr := range attrs {
		attr.Expr = decodedExpression{attr.Expr, func(value cty.Value) {
			if b.scope != nil {
				_ = cty.Walk(value, func(_ cty.Path, part cty.Value) (bool, error) {
					if !part.HasMark(sensitiveMark) {
						return true, nil
					}
					recordSensitive(b.scope, part)
					return false, nil
				})
			}
			if b.onMark != nil {
				b.onMark(b.block, attr.Name)
			}
		}}
	}
}

type decodedExpression struct {
	hcl.Expression
	onSensitive func(cty.Value)
}

func (e decodedExpression) Value(ctx *hcl.EvalContext) (cty.Value, hcl.Diagnostics) {
	value, diags := e.Expression.Value(ctx)
	if diags.HasErrors() || !value.HasMarkDeep(sensitiveMark) {
		return value, diags
	}
	e.onSensitive(value)
	value, _ = value.UnmarkDeep()
	return value, diags
}

// SensitiveValues returns the scalar values of marked variables after all overrides.
func (variables Variables) SensitiveValues(names map[string]bool) []string {
	secrets := make([]string, 0, len(names))
	for name, sensitive := range names {
		if sensitive {
			secrets = appendSensitiveValues(secrets, variables[name])
		}
	}
	return secrets
}

// Go callers can supply typed collections that templates traverse before deployment.
func appendSensitiveValues(dst []string, value any) []string {
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Invalid:
		return dst
	case reflect.Map, reflect.Slice, reflect.Array:
		for _, child := range v.Seq2() {
			dst = appendSensitiveValues(dst, child.Interface())
		}
		return dst
	default:
		return appendScalarValues(dst, value)
	}
}

// appendScalarValues appends non-empty renderings of one scalar for templates and Flatten.
//
// Currently, [int], [float64], [string], and [bool] are handled explicitly. All
// other types are formatted with [fmt.Sprint].
func appendScalarValues(dst []string, value any) []string {
	switch v := value.(type) {
	case int:
		return append(dst, strconv.Itoa(v))

	case float64:
		text := fmt.Sprint(v)
		dst = append(dst, text)
		if fixed := strconv.FormatFloat(v, 'f', -1, 64); fixed != text {
			dst = append(dst, fixed)
		}
		return dst

	case string:
		if v != "" {
			dst = append(dst, v)
		}
		return dst

	case bool:
		if v {
			return append(dst, "true")
		}
		return append(dst, "false")

	default:
		if text := fmt.Sprint(v); text != "" {
			dst = append(dst, text)
		}
		return dst
	}
}

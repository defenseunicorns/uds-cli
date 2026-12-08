// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

// sysVars returns the cty.Value for the built-in "sys" namespace injected into
// every bundle.uds.hcl eval context. Currently exposes sys.arch, which reflects
// the bundle's effective target architecture (CLI/HCL/defaults override the
// runtime default; see config_resolver). An empty arch falls back to runtime.GOARCH.
func sysVars(arch string) cty.Value {
	if arch == "" {
		arch = runtime.GOARCH
	}
	return cty.ObjectVal(map[string]cty.Value{
		"arch": cty.StringVal(arch),
	})
}

// hclFunctions is shared by every Next HCL document. Only a file-backed source can read files.
func hclFunctions(baseDir string, scope *redact.Scope) map[string]function.Function {
	funcs := map[string]function.Function{"sensitive": sensitiveFunction(scope)}
	if baseDir != "" {
		funcs["file"] = newFileFunction(baseDir)
	}
	return funcs
}

// sensitiveMark connects HCL evaluation, redaction flags, and defaults serialization.
const sensitiveMark = "sensitive"

func sensitiveFunction(scope *redact.Scope) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{{Name: "value", Type: cty.DynamicPseudoType, AllowNull: true}},
		Type:   func(args []cty.Value) (cty.Type, error) { return args[0].Type(), nil },
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			recordSensitive(scope, args[0])
			return args[0].Mark(sensitiveMark), nil
		},
	})
}

// newFileFunction returns the file() implementation for a file-backed HCL document.
func newFileFunction(baseDir string) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name: "path",
				Type: cty.String,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			return readFileValue(baseDir, args[0].AsString())
		},
	})
}

// readFileValue reads a file for evaluation by the HCL file function.
func readFileValue(baseDir, path string) (cty.Value, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(baseDir, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return cty.NilVal, fmt.Errorf("stat file %q: %w: %w", path, ErrReadFile, err)
	}
	if !info.Mode().IsRegular() {
		return cty.NilVal, fmt.Errorf("file %q is not a regular file: %w", path, ErrInvalidFile)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return cty.NilVal, fmt.Errorf("read file %q: %w: %w", path, ErrReadFile, err)
	}
	if !utf8.Valid(contents) {
		return cty.NilVal, fmt.Errorf("file %q is not valid UTF-8: %w", path, ErrInvalidFile)
	}
	return cty.StringVal(string(contents)), nil
}

// rejectFileFunctionWithoutSourcePath rejects file() for in-memory HCL. Unlike
// ParseBundleFile, ParseBundleBytes has no stable directory for relative paths.
func rejectFileFunctionWithoutSourcePath(hclFile *hcl.File, fileKind string) error {
	body, ok := hclFile.Body.(*hclsyntax.Body)
	if !ok {
		return ErrUnexpectedHCLBody
	}

	callRange := functionCallRange(body, "file")
	if callRange == nil {
		return nil
	}

	return fmt.Errorf("file() requires a file-backed bundle source; %s cannot use file() at %s: %w", fileKind, callRange, ErrFileFunctionUnavailable)
}

// MaterializeDefaultsFile resolves file() calls in a defaults file.
func MaterializeDefaultsFile(ctx context.Context, path string) ([]byte, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w %q: %w", ErrReadDefaultsFile, path, err)
	}
	scope := redact.FromContext(ctx)
	parsed, err := parseDefaultsContent(src, path, filepath.Dir(path), scope)
	if err != nil {
		return nil, err
	}
	return parsed.materialize()
}

// evaluatedFile keeps the source and bindings used to produce an artifact snapshot.
type evaluatedFile struct {
	file    *hcl.File
	context *hcl.EvalContext
}

func (f evaluatedFile) materialize() ([]byte, error) {
	body, ok := f.file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, ErrUnexpectedHCLBody
	}
	expressions := fileCallContainingExpressions(body, f.context.Variables["local"])
	type replacement struct {
		start, end int
		value      []byte
	}
	replacements := make([]replacement, 0, len(expressions))
	for _, expr := range expressions {
		r := expr.Range()
		value, diags := expr.Value(f.context)
		if diags.HasErrors() {
			return nil, fmt.Errorf("evaluating HCL expression containing file() in %q: %w: %w", r.Filename, ErrEvaluateHCLExpression, NewHCLDiagnosticError(diags))
		}
		replacements = append(replacements, replacement{r.Start.Byte, r.End.Byte, valueTokens(value).Bytes()})
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].start > replacements[j].start })
	out := append([]byte(nil), f.file.Bytes...)
	for _, replacement := range replacements {
		replaced := make([]byte, 0, len(out)-replacement.end+replacement.start+len(replacement.value))
		replaced = append(replaced, out[:replacement.start]...)
		replaced = append(replaced, replacement.value...)
		out = append(replaced, out[replacement.end:]...)
	}
	return out, nil
}

func valueTokens(value cty.Value) hclwrite.Tokens {
	value, marks := value.Unmark()
	var tokens hclwrite.Tokens
	switch {
	case value.IsNull():
		tokens = hclwrite.TokensForValue(value)
	case value.Type().IsObjectType() || value.Type().IsMapType():
		var parts []hclwrite.ObjectAttrTokens
		it := value.ElementIterator()
		for it.Next() {
			key, elem := it.Element()
			parts = append(parts, hclwrite.ObjectAttrTokens{Name: hclwrite.TokensForValue(key), Value: valueTokens(elem)})
		}
		tokens = hclwrite.TokensForObject(parts)
	case value.Type().IsTupleType() || value.Type().IsListType() || value.Type().IsSetType():
		var parts []hclwrite.Tokens
		it := value.ElementIterator()
		for it.Next() {
			_, elem := it.Element()
			parts = append(parts, valueTokens(elem))
		}
		tokens = hclwrite.TokensForTuple(parts)
	default:
		tokens = hclwrite.TokensForValue(value)
	}
	if _, ok := marks[sensitiveMark]; ok {
		tokens = hclwrite.TokensForFunctionCall("sensitive", tokens)
	}
	return tokens
}

// fileCallContainingExpressions returns attribute expressions that contain a file()
// call. Materializing the entire expression preserves HCL's iterator scopes and
// lazy conditional evaluation when the expression is evaluated.
func fileCallContainingExpressions(root *hclsyntax.Body, locals cty.Value) []hcl.Expression {
	var expressions []hcl.Expression
	var collect func(*hclsyntax.Body, bool)
	collect = func(body *hclsyntax.Body, isLocals bool) {
		for name, attr := range body.Attributes {
			if functionCallRange(attr.Expr, "file") == nil {
				continue
			}
			var expr hcl.Expression = attr.Expr
			if isLocals {
				// Capture the value already read while resolving dependencies.
				expr = hcl.StaticExpr(locals.GetAttr(name), expr.Range())
			}
			expressions = append(expressions, expr)
		}
		for _, block := range body.Blocks {
			collect(block.Body, body == root && block.Type == "locals")
		}
	}
	collect(root, false)
	return expressions
}

// functionCallRange returns a source location for a call to name in an HCL syntax tree.
func functionCallRange(root hclsyntax.Node, name string) *hcl.Range {
	var found *hcl.Range
	_ = hclsyntax.VisitAll(root, func(node hclsyntax.Node) hcl.Diagnostics {
		if call, ok := node.(*hclsyntax.FunctionCallExpr); ok && call.Name == name && found == nil {
			r := call.Range()
			found = &r
		}
		return nil
	})
	return found
}

// localDependencies returns the local.<name> references used by an expression
func localDependencies(expr hcl.Expression) []string {
	var deps []string
	seen := map[string]struct{}{}

	for _, traversal := range expr.Variables() {
		if len(traversal) < 2 {
			continue
		}

		root, ok := traversal[0].(hcl.TraverseRoot)
		if !ok || root.Name != "local" {
			continue
		}

		var dep string

		switch step := traversal[1].(type) {
		case hcl.TraverseAttr:
			dep = step.Name
		case hcl.TraverseIndex:
			if step.Key.Type() != cty.String {
				continue
			}
			dep = step.Key.AsString()
		default:
			continue
		}

		if _, exists := seen[dep]; exists {
			continue
		}

		seen[dep] = struct{}{}
		deps = append(deps, dep)
	}

	return deps
}

// topoSortLocals orders local names so each local is evaluated after the locals it references
func topoSortLocals(sourceOrder []string, exprs map[string]hcl.Expression, deps map[string][]string) ([]string, error) {
	const (
		unvisited = iota
		visiting
		visited
	)

	state := make(map[string]int)
	stack := []string{}
	stackIndex := map[string]int{}
	order := make([]string, 0, len(exprs))

	var visit func(string) error
	visit = func(name string) error {
		switch state[name] {
		case visiting:
			start := stackIndex[name]
			cycle := append([]string(nil), stack[start:]...)
			cycle = append(cycle, name)
			return &CyclicLocalDependencyError{
				Cycle: cycle,
			}
		case visited:
			return nil
		}

		state[name] = visiting
		stackIndex[name] = len(stack)
		stack = append(stack, name)

		for _, dep := range deps[name] {
			if _, ok := exprs[dep]; !ok {
				return &UndefinedLocalDependencyError{
					Name:     dep,
					Position: exprs[name].Range(),
				}
			}

			if err := visit(dep); err != nil {
				return err
			}
		}

		stack = stack[:len(stack)-1]
		delete(stackIndex, name)

		state[name] = visited
		order = append(order, name)

		return nil
	}

	for _, name := range sourceOrder {
		if err := visit(name); err != nil {
			return nil, err
		}
	}

	return order, nil
}

// fileContext evaluates file-scoped locals in dependency order using the supplied namespaces.
func fileContext(hclFile *hcl.File, funcs map[string]function.Function, namespaces map[string]cty.Value) (*hcl.EvalContext, error) {
	schema := &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{
			{Type: "locals"},
		},
	}

	content, _, diags := hclFile.Body.PartialContent(schema)
	if diags.HasErrors() {
		return nil, &LocalsBlockError{Diagnostic: NewHCLDiagnosticError(diags)}
	}

	exprs := make(map[string]hcl.Expression)
	deps := make(map[string][]string)
	sourceOrder := make([]string, 0)

	for _, block := range content.Blocks {
		attrs, diags := block.Body.JustAttributes()
		if diags.HasErrors() {
			return nil, &LocalsAttributeError{Diagnostic: NewHCLDiagnosticError(diags)}
		}

		// JustAttributes returns a map, so sort by source position before building sourceOrder
		names := slices.Collect(maps.Keys(attrs))
		slices.SortFunc(names, func(a, b string) int {
			posA := attrs[a].Expr.Range().Start
			posB := attrs[b].Expr.Range().Start

			return cmp.Or(
				cmp.Compare(posA.Byte, posB.Byte),
				cmp.Compare(a, b),
			)
		})

		for _, name := range names {
			attr := attrs[name]

			// catch already defined variables
			if existing, exists := exprs[name]; exists {
				return nil, &DuplicateLocalError{name, existing.Range(), attr.Expr.Range()}
			}

			exprs[name] = attr.Expr
			deps[name] = localDependencies(attr.Expr)
			sourceOrder = append(sourceOrder, name)
		}
	}

	order, err := topoSortLocals(sourceOrder, exprs, deps)
	if err != nil {
		return nil, err
	}

	locals := make(map[string]cty.Value)
	variables := map[string]cty.Value{"local": cty.EmptyObjectVal}
	maps.Copy(variables, namespaces)
	ctx := &hcl.EvalContext{Functions: funcs, Variables: variables}
	for _, name := range order {
		val, diags := exprs[name].Value(ctx)
		if diags.HasErrors() {
			return nil, &LocalEvaluationError{Name: name, Diagnostic: NewHCLDiagnosticError(diags)}
		}
		locals[name] = val
		ctx.Variables["local"] = cty.ObjectVal(locals)
	}
	return ctx, nil
}

// decodePackageDependsOn extracts depends_on from a package's Remain body as HCL traversals.
// The syntax is: depends_on = [package.core_base, package.core_logging]
// Each element must be a static traversal referencing "package.<name>".
func decodePackageDependsOn(body hcl.Body) ([]decodedPackageRef, error) {
	attrSchema := &hcl.BodySchema{
		Attributes: []hcl.AttributeSchema{
			{Name: "depends_on"},
		},
	}

	content, _, diags := body.PartialContent(attrSchema)
	if diags.HasErrors() {
		return nil, fmt.Errorf("%w from depends_on attribute: %w", ErrReadPackageDependencies, NewHCLDiagnosticError(diags))
	}

	attr, exists := content.Attributes["depends_on"]
	if !exists {
		return nil, nil // depends_on is optional
	}

	// Get the list of expressions
	exprs, diags := hcl.ExprList(attr.Expr)
	if diags.HasErrors() {
		return nil, fmt.Errorf("depends_on must be a list of package references: %w: %w", ErrInvalidPackageDependencies, NewHCLDiagnosticError(diags))
	}

	var refs []decodedPackageRef
	for _, expr := range exprs {
		// Each element must be a static traversal (e.g., package.core_base)
		traversal, diags := hcl.AbsTraversalForExpr(expr)
		if diags.HasErrors() {
			return nil, fmt.Errorf("depends_on element must be a package reference (e.g., package.core_base): %w: %w", ErrInvalidPackageReference, NewHCLDiagnosticError(diags))
		}

		// Validate the traversal structure: must be "package.<name>"
		if len(traversal) != 2 {
			return nil, newHCLDiagnosticError(expr.Range().Start, "invalid depends_on reference: expected package.<name>", ErrInvalidPackageReference)
		}

		root, ok := traversal[0].(hcl.TraverseRoot)
		if !ok || root.Name != "package" {
			return nil, newHCLDiagnosticError(expr.Range().Start, "invalid depends_on reference: must start with 'package'", ErrInvalidPackageReference)
		}

		attrStep, ok := traversal[1].(hcl.TraverseAttr)
		if !ok {
			return nil, newHCLDiagnosticError(expr.Range().Start, "invalid depends_on reference: expected package.<name>", ErrInvalidPackageReference)
		}

		refs = append(refs, decodedPackageRef{
			Name:      attrStep.Name,
			Traversal: traversal,
		})
	}

	return refs, nil
}

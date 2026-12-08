// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

const (
	// BundleDefaultsFileName is the name of the optional bundle-level defaults file.
	BundleDefaultsFileName = "defaults.uds.hcl"
	// UDSCacheDirName is the name of the directory containing cached UDS content.
	UDSCacheDirName = ".uds-cache"
	// MaxConcurrency is the upper bound for parallel package deploys within a level.
	MaxConcurrency = 25
)

// Variables contains user-defined configuration values. Nested objects are
// represented as Variables and list-like values as []any.
type Variables map[string]any

// UDSBundleConfig represents the parsed content of config.uds.hcl. Variables
// are decoded from the remaining free-form HCL body after structured blocks.
type UDSBundleConfig struct {
	Options               *ConfigOptions         `hcl:"options,block"`
	SignatureVerification *SignatureVerification `hcl:"signature_verification,block"`
	Variables             Variables              // populated after decode from Remain
	SensitiveOptions      map[string]bool
	SensitiveVariables    map[string]bool
	Remain                hcl.Body `hcl:",remain"` // captures variables and any other unstructured top-level attributes
}

// SignatureVerification holds consumer-owned bundle signature trust material.
type SignatureVerification struct {
	PublicKey string               `hcl:"public_key,optional"`
	Keyless   *KeylessVerification `hcl:"keyless,block"`
}

// KeylessVerification holds keyless trust constraints from config.uds.hcl.
type KeylessVerification struct {
	CertificateIdentity         string `hcl:"certificate_identity,optional"`
	CertificateIdentityRegexp   string `hcl:"certificate_identity_regexp,optional"`
	CertificateOIDCIssuer       string `hcl:"certificate_oidc_issuer,optional"`
	CertificateOIDCIssuerRegexp string `hcl:"certificate_oidc_issuer_regexp,optional"`
	TrustedRoot                 string `hcl:"trusted_root,optional"`
}

// ConfigOptions holds bundle-component CLI options from the options block.
// All fields are optional; unset values use the operation defaults.
type ConfigOptions struct {
	LogLevel              string           `hcl:"log_level,optional"`
	Architecture          string           `hcl:"architecture,optional"`
	PlainHTTP             bool             `hcl:"plain_http,optional"`
	SkipTLSVerify         bool             `hcl:"skip_tls_verify,optional"`
	CacheDir              string           `hcl:"uds_cache,optional"`
	TmpDir                string           `hcl:"tmp_dir,optional"`
	Concurrency           int              `hcl:"concurrency,optional"`
	SkipArchitectureCheck bool             `hcl:"skip_architecture_check,optional"`
	ZarfInit              *ZarfInitOptions `hcl:"zarf_init,block"`
}

// ZarfInitOptions holds Zarf initialization settings supplied during deployment.
type ZarfInitOptions struct {
	RegistryURL          string `hcl:"registry_url,optional"`
	RegistryMode         string `hcl:"registry_mode,optional"`
	RegistryPort         int    `hcl:"registry_port,optional"`
	RegistrySecret       string `hcl:"registry_secret,optional"`
	RegistryPushUsername string `hcl:"registry_push_username,optional"`
	RegistryPushPassword string `hcl:"registry_push_password,optional"`
	RegistryPullUsername string `hcl:"registry_pull_username,optional"`
	RegistryPullPassword string `hcl:"registry_pull_password,optional"`
	GitURL               string `hcl:"git_url,optional"`
	GitPushUsername      string `hcl:"git_push_username,optional"`
	GitPushPassword      string `hcl:"git_push_password,optional"`
	GitPullUsername      string `hcl:"git_pull_username,optional"`
	GitPullPassword      string `hcl:"git_pull_password,optional"`
	InjectorImage        string `hcl:"injector_image,optional"`
	InjectorPort         int    `hcl:"injector_port,optional"`
	AgentMutationPolicy  string `hcl:"agent_mutation_policy,optional"`
	AgentTLSCA           string `hcl:"agent_tls_ca,optional"`
	AgentTLSCert         string `hcl:"agent_tls_cert,optional"`
	AgentTLSKey          string `hcl:"agent_tls_key,optional"`
}

// ParseBundleConfig reads and parses a config.uds.hcl file.
// It uses gohcl.DecodeBody to decode the options block via HCL struct tags on
// UDSBundleConfig, and hcl:",remain" to capture the free-form variables attribute
// which is then manually extracted and converted from cty.Value to Variables.
func (p *HCLParser) ParseBundleConfig(ctx context.Context, filePath string) (*UDSBundleConfig, error) {
	if filePath == "" {
		return nil, EmptyParameterError{Name: "filePath"}
	}
	src, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("%w %q: %w", ErrReadConfigFile, filePath, err)
	}
	cfg, err := ParseBundleConfigFileContent(ctx, filePath, src)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// ParseBundleConfigFileContent evaluates a saved config snapshot using its
// path to resolve relative file() calls. If only variables fail, it returns
// the decoded config alongside the error.
func ParseBundleConfigFileContent(ctx context.Context, filePath string, src []byte) (*UDSBundleConfig, error) {
	hclFile, hclDiagnostics := hclsyntax.ParseConfig(src, filePath, hcl.Pos{Line: 1, Column: 1})
	if hclDiagnostics.HasErrors() {
		return nil, fmt.Errorf("%w %q: %w", ErrParseConfig, filePath, NewHCLDiagnosticError(hclDiagnostics))
	}
	scope := redact.FromContext(ctx)
	funcs := hclFunctions(filepath.Dir(filePath), scope)
	evalContext, err := fileContext(hclFile, funcs, nil)
	if err != nil {
		return nil, fmt.Errorf("%w from %q: %w", ErrExtractLocals, filePath, err)
	}
	cfg := &UDSBundleConfig{}
	diags := decodeStructured(hclFile, evalContext, cfg, scope, func(block, name string) {
		if block == "options" {
			if cfg.SensitiveOptions == nil {
				cfg.SensitiveOptions = make(map[string]bool)
			}
			cfg.SensitiveOptions[name] = true
		}
	})
	if diags.HasErrors() {
		return nil, fmt.Errorf("%w from %q: %w", ErrDecodeConfig, filePath, NewHCLDiagnosticError(diags))
	}

	// Extract the free-form variables attribute from Remain
	if cfg.Remain != nil {
		vars, sensitive, err := extractVariablesFromRemain(cfg.Remain, evalContext, filePath, scope)
		if err != nil {
			return cfg, err
		}
		cfg.Variables = vars
		cfg.SensitiveVariables = sensitive
	}

	return cfg, nil
}

// SensitiveValues returns the resolved text of marked options using their HCL field names.
func (o ConfigOptions) SensitiveValues(names map[string]bool) []string {
	if len(names) == 0 {
		return nil
	}
	var result []string
	fields := reflect.ValueOf(o)
	for i := 0; i < fields.NumField(); i++ {
		name, _, _ := strings.Cut(fields.Type().Field(i).Tag.Get("hcl"), ",")
		if names[name] {
			if text := fmt.Sprint(fields.Field(i).Interface()); text != "" {
				result = append(result, text)
			}
		}
	}
	return result
}

// extractVariablesFromRemain extracts the optional "variables" attribute from the
// remaining HCL body. Variables are free-form (arbitrary nesting of scalars and objects),
// so they can't be decoded via struct tags and must be manually converted from cty.Value.
func extractVariablesFromRemain(body hcl.Body, evalContext *hcl.EvalContext, source string, scope *redact.Scope) (Variables, map[string]bool, error) {
	schema := &hcl.BodySchema{
		Attributes: []hcl.AttributeSchema{
			{Name: "variables", Required: false},
		},
	}

	content, _, diags := body.PartialContent(schema)
	if diags.HasErrors() {
		return nil, nil, fmt.Errorf("%w from %q: %w", ErrReadVariables, source, NewHCLDiagnosticError(diags))
	}

	attr, ok := content.Attributes["variables"]
	if !ok {
		return nil, nil, nil
	}

	return evaluateVariables(attr.Expr, evalContext, source, scope)
}

func evaluateVariables(expr hcl.Expression, evalContext *hcl.EvalContext, source string, scope *redact.Scope) (Variables, map[string]bool, error) {
	val, diags := expr.Value(evalContext)
	if diags.HasErrors() {
		return nil, nil, fmt.Errorf("%w from %q: %w", ErrEvaluateVariables, source, NewHCLDiagnosticError(diags))
	}
	return decodeVariables(val, source, scope)
}

func decodeVariables(val cty.Value, source string, scope *redact.Scope) (Variables, map[string]bool, error) {
	sensitive := markedTopLevelVariables(val)
	val, _ = val.UnmarkDeep()

	goVal, err := ctyValueToGo(val)
	if err != nil {
		return nil, nil, fmt.Errorf("%w from %q", ErrConvertVariables, source)
	}

	m, ok := goVal.(Variables)
	if !ok {
		return nil, nil, fmt.Errorf("variables must be an object, got %T: %w", goVal, ErrInvalidVariables)
	}

	scope.Add(m.SensitiveValues(sensitive)...)
	return m, sensitive, nil
}

func markedTopLevelVariables(val cty.Value) map[string]bool {
	if !val.IsKnown() || val.IsNull() || !val.Type().IsObjectType() {
		return nil
	}
	sensitive := make(map[string]bool)
	for name := range val.Type().AttributeTypes() {
		_, marks := val.GetAttr(name).UnmarkDeep()
		if _, ok := marks[sensitiveMark]; ok {
			sensitive[name] = true
		}
	}
	if len(sensitive) == 0 {
		return nil
	}
	return sensitive
}

// ctyValueToGo recursively converts a cty.Value to a Go value.
// Supported cty types: String → string, Number → float64, Bool → bool,
// Object → Variables (recursive), Tuple/List/Set → []any (recursive).
// Null and unknown values return an error at any depth. Set iteration order
// is stable per cty value but not user-controlled; prefer lists when order matters.
//
// cty.Map is intentionally not supported. HCL literal `{a=1,b=2}` always
// produces a cty.Object, never a cty.Map; reaching the Map branch would
// require functions like tomap() or typed inputs, neither of which our
// parser enables. A Map
// surfacing here is therefore a contract violation, and we let the loud-fail
// default branch report it as an unsupported variable type.
func ctyValueToGo(val cty.Value) (any, error) {
	if val.IsNull() {
		return nil, fmt.Errorf("null values are not supported in config: %w", ErrInvalidVariables)
	}
	if !val.IsKnown() {
		return nil, fmt.Errorf("unknown values are not supported in config: %w", ErrInvalidVariables)
	}

	ty := val.Type()
	switch {
	case ty == cty.String:
		return val.AsString(), nil
	case ty == cty.Number:
		f, _ := val.AsBigFloat().Float64()
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, fmt.Errorf("number is outside the supported float64 range: %w", ErrInvalidVariables)
		}
		return f, nil
	case ty == cty.Bool:
		return val.True(), nil
	case ty.IsObjectType():
		// Iterate attributes in sorted order so error messages on multi-attribute
		// failures are deterministic (Go map iteration order is randomized).
		out := make(Variables)
		names := slices.Sorted(maps.Keys(ty.AttributeTypes()))
		for _, k := range names {
			child, err := ctyValueToGo(val.GetAttr(k))
			if err != nil {
				return nil, fmt.Errorf("%q: %w", k, err)
			}
			out[k] = child
		}
		return out, nil
	case ty.IsTupleType(), ty.IsListType(), ty.IsSetType():
		out := make([]any, 0, val.LengthInt())
		it := val.ElementIterator()
		i := 0
		for it.Next() {
			_, elem := it.Element()
			child, err := ctyValueToGo(elem)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out = append(out, child)
			i++
		}
		return out, nil
	default:
		// Loud-fail backstop — silent drops must not occur.
		return nil, fmt.Errorf("unsupported variable type: %s: %w", ty.FriendlyName(), ErrUnsupportedVariableType)
	}
}

// ParseValuesTemplate parses a values template with deployment's missing-key
// behavior. Callers choose whether to execute it and where rendered output goes.
func ParseValuesTemplate(name, source string) (*template.Template, error) {
	return template.New(name).Option("missingkey=error").Parse(source)
}

// ParseSetVariables parses key=value CLI entries into deploy-time variables.
// Booleans, numbers, lists, objects, and explicitly quoted strings use HCL
// syntax, as do expressions containing sensitive(). Other values are unquoted strings.
func ParseSetVariables(ctx context.Context, entries []string) (Variables, map[string]bool, error) {
	variables := make(Variables, len(entries))
	var sensitive map[string]bool
	evalContext := &hcl.EvalContext{Functions: hclFunctions("", redact.FromContext(ctx))}
	for _, entry := range entries {
		key, rawValue, found := strings.Cut(entry, "=")
		key = strings.TrimSpace(key)
		rawValue = strings.TrimSpace(rawValue)
		if !found || key == "" || rawValue == "" {
			return nil, nil, errors.New("invalid --set value; expected key=value")
		}

		value, marked, err := parseSetValue(rawValue, evalContext)
		if err != nil {
			return nil, nil, fmt.Errorf("parsing --set variable %q: %w", key, err)
		}
		variables[key] = value
		if marked {
			if sensitive == nil {
				sensitive = make(map[string]bool)
			}
			sensitive[key] = true
		}
	}
	return variables, sensitive, nil
}

func parseSetValue(raw string, evalContext *hcl.EvalContext) (any, bool, error) {
	requiresHCL := raw == "true" || raw == "false" || raw == "null" ||
		strings.HasPrefix(raw, `"`) || strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{")

	requiresHCL = requiresHCL || hasSensitiveCallTokens([]byte(raw))
	expr, diags := hclsyntax.ParseExpression([]byte(raw), "--set", hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		if !requiresHCL {
			return raw, false, nil
		}
		return nil, false, fmt.Errorf("parsing HCL --set value: %w: %w", ErrInvalidVariables, NewHCLDiagnosticError(diags))
	}
	value, diags := expr.Value(evalContext)
	if diags.HasErrors() {
		if !requiresHCL {
			return raw, false, nil
		}
		return nil, false, fmt.Errorf("evaluating HCL --set value: %w: %w", ErrInvalidVariables, NewHCLDiagnosticError(diags))
	}
	if !requiresHCL && value.Type() != cty.Number {
		return raw, false, nil
	}

	value, marks := value.UnmarkDeep()
	converted, err := ctyValueToGo(value)
	if err != nil {
		return nil, false, fmt.Errorf("converting --set value: %w", ErrInvalidVariables)
	}
	return converted, marks.Has(sensitiveMark), nil
}

// ParseDefaults reads a defaults file from disk and validates it.
// A valid defaults file contains an optional variables attribute and locals blocks.
// It returns the variables and their top-level sensitivity marks.
func ParseDefaults(ctx context.Context, path string) (Variables, map[string]bool, error) {
	if path == "" {
		return nil, nil, EmptyParameterError{Name: "path"}
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w %q: %w", ErrReadDefaultsFile, path, err)
	}
	parsed, err := parseDefaultsContent(src, path, filepath.Dir(path), redact.FromContext(ctx))
	if err != nil {
		return nil, nil, err
	}
	return parsed.variables, parsed.sensitive, nil
}

// ParseDefaultsBytes returns defaults variables and their top-level sensitivity without enabling file-backed expressions.
func ParseDefaultsBytes(ctx context.Context, src []byte) (Variables, map[string]bool, error) {
	if len(src) == 0 {
		return nil, nil, EmptyParameterError{Name: "src"}
	}
	parsed, err := parseDefaultsContent(src, BundleDefaultsFileName, "", redact.FromContext(ctx))
	if err != nil {
		return nil, nil, err
	}
	return parsed.variables, parsed.sensitive, nil
}

type parsedDefaults struct {
	evaluatedFile
	variables Variables
	sensitive map[string]bool
}

// ParseDefaultsFileContent evaluates a saved defaults snapshot using its path
// to resolve relative file() calls.
func ParseDefaultsFileContent(ctx context.Context, path string, src []byte) (Variables, map[string]bool, error) {
	parsed, err := parseDefaultsContent(src, path, filepath.Dir(path), redact.FromContext(ctx))
	if err != nil {
		return nil, nil, err
	}
	return parsed.variables, parsed.sensitive, nil
}

// parseDefaultsContent decodes variables from defaults HCL content.
func parseDefaultsContent(src []byte, path, baseDir string, scope *redact.Scope) (*parsedDefaults, error) {
	hclFile, diags := hclsyntax.ParseConfig(src, path, hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return nil, fmt.Errorf("%w %q: %w", ErrParseDefaults, path, NewHCLDiagnosticError(diags))
	}
	if baseDir == "" {
		if err := rejectFileFunctionWithoutSourcePath(hclFile, "defaults.uds.hcl"); err != nil {
			return nil, err
		}
	}
	content, diags := hclFile.Body.Content(&hcl.BodySchema{
		Attributes: []hcl.AttributeSchema{{Name: "variables"}},
		Blocks:     []hcl.BlockHeaderSchema{{Type: "locals"}},
	})
	if diags.HasErrors() {
		// Native HCL reports unknown attributes in map order. Present errors in source order.
		slices.SortFunc(diags, func(a, b *hcl.Diagnostic) int {
			return cmp.Compare(a.Subject.Start.Byte, b.Subject.Start.Byte)
		})
		var schemaErrors []error
		for _, d := range diags {
			diagnostic := NewHCLDiagnosticError(hcl.Diagnostics{d})
			if d.Summary == "Unsupported argument" || d.Summary == "Unsupported block type" {
				// These schema diagnostics describe names and suggestions, never expression values.
				diagnostic.reason = d.Detail
			}
			schemaErrors = append(schemaErrors, diagnostic)
		}
		return nil, fmt.Errorf("%w %q: %w", ErrInvalidDefaults, path, errors.Join(schemaErrors...))
	}

	evalContext, err := fileContext(hclFile, hclFunctions(baseDir, scope), nil)
	if err != nil {
		return nil, fmt.Errorf("%w from %q: %w", ErrExtractLocals, path, err)
	}
	parsed := &parsedDefaults{evaluatedFile: evaluatedFile{file: hclFile, context: evalContext}}
	if attr := content.Attributes["variables"]; attr != nil {
		parsed.variables, parsed.sensitive, err = evaluateVariables(attr.Expr, evalContext, path, scope)
		if err != nil {
			return nil, err
		}
	}
	return parsed, nil
}

// MergeVariables deep-merges variables from overrides into base, returning a new Variables map.
// The base is deep-copied so callers can mutate the result without affecting their inputs.
// Nested Variables are deep-merged; everything else (scalars, lists) is replaced wholesale,
// matching Helm overlay conventions.
func MergeVariables(base, overrides Variables) Variables {
	if base == nil && overrides == nil {
		return nil
	}
	result := deepCopyVariables(base)
	if result == nil {
		result = make(Variables)
	}
	deepMerge(result, overrides)
	return result
}

// MergeSensitiveVariables unions top-level sensitivity marks; true marks remain sticky through overrides.
func MergeSensitiveVariables(base, overrides map[string]bool) map[string]bool {
	if len(base)+len(overrides) == 0 {
		return nil
	}
	merged := make(map[string]bool, len(base)+len(overrides))
	for name, sensitive := range base {
		merged[name] = sensitive
	}
	for name, sensitive := range overrides {
		merged[name] = merged[name] || sensitive
	}
	return merged
}

// deepCopyVariables returns a deep copy of v. nil maps copy to nil.
func deepCopyVariables(v Variables) Variables {
	if v == nil {
		return nil
	}
	out := make(Variables, len(v))
	for k, val := range v {
		out[k] = deepCopyAny(val)
	}
	return out
}

// deepCopySlice returns a deep copy of s. nil slices copy to nil.
func deepCopySlice(s []any) []any {
	if s == nil {
		return nil
	}
	out := make([]any, len(s))
	for i, val := range s {
		out[i] = deepCopyAny(val)
	}
	return out
}

// deepCopyAny dispatches on the dynamic type of an element drawn from a Variables
// or []any. Scalars are value-typed and shared safely.
//
// The HCL parser only produces Variables for nested objects (never bare
// map[string]any). A bare map[string]any here means a non-HCL caller violated
// that contract: aliasing it would silently propagate the bad shape into
// merge/flatten/templating, so we panic at the copy site to surface the bug
// at its origin rather than letting it tunnel further downstream.
func deepCopyAny(v any) any {
	switch t := v.(type) {
	case Variables:
		return deepCopyVariables(t)
	case []any:
		return deepCopySlice(t)
	case map[string]any:
		panic(fmt.Sprintf("bare map[string]any in Variables (key contract violation); use Variables — got %v", t))
	default:
		return t
	}
}

// deepMerge recursively merges src into dst. Nested Variables are deep-merged;
// any other type (incl. []any) is replaced wholesale (Helm overlay convention).
// dst is mutated in place; src is not modified, and src-side nested maps/slices
// are deep-copied so the result never aliases src.
func deepMerge(dst, src Variables) {
	for k, sv := range src {
		if dv, exists := dst[k]; exists {
			if dm, dOK := dv.(Variables); dOK {
				if sm, sOK := sv.(Variables); sOK {
					deepMerge(dm, sm)
					continue
				}
			}
		}
		dst[k] = deepCopyAny(sv)
	}
}

// Flatten returns the top-level values as an uppercased string map suitable for
// Zarf's SetVariables passthrough. Only scalar types (string, float64, bool) are
// included; non-scalar values (lists, nested Variables, other types) are silently
// skipped and must be passed to Zarf via values_files instead.
//
// Complex types are excluded because values_files is the proper channel for them.
// Templates already handle nested Variables natively, and skipping non-scalars
// steers authors toward the values_files path rather than introducing a footgun
// where chart authors would need to JSON-decode Zarf var tokens.
//
// Example:
//
//	Input:  Variables{"domain": "uds.dev", "ports": []any{1.0, 2.0}, "nested": Variables{"key": "val"}}
//	Output: map[string]string{"DOMAIN": "uds.dev"}  (ports and nested skipped)
func (v Variables) Flatten() map[string]string {
	out := make(map[string]string, len(v))
	for k, val := range v {
		upper := strings.ToUpper(k)
		switch s := val.(type) {
		case string:
			out[upper] = s
		case float64:
			out[upper] = strconv.FormatFloat(s, 'f', -1, 64)
		case bool:
			out[upper] = strconv.FormatBool(s)
		default:
			// Skip non-scalar types ([]any, Variables, etc.) silently.
			// They belong in values_files where templates can process them natively.
		}
	}
	return out
}

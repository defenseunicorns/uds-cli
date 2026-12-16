// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

var (
	ErrConfigRequired             = errors.New("config is required")
	ErrConfigGlobalRequired       = errors.New("config.Global is required")
	ErrConfigOptionsRequired      = errors.New("config.Options is required")
	ErrInvalidConcurrency         = errors.New("invalid concurrency")
	ErrInvalidTemporaryDirectory  = errors.New("invalid temporary directory")
	ErrInvalidZarfInitOptions     = errors.New("invalid Zarf init options")
	ErrInvalidAgentTLS            = errors.New("invalid Zarf agent TLS")
	ErrReadBundleFile             = errors.New("cannot read bundle file")
	ErrParseHCL                   = errors.New("failed to parse HCL")
	ErrDecodeBundle               = errors.New("failed to decode bundle")
	ErrDecodePackageMetadata      = errors.New("failed to decode package metadata")
	ErrDecodePackageDependencies  = errors.New("failed to decode package dependencies")
	ErrReadFile                   = errors.New("reading file")
	ErrInvalidFile                = errors.New("invalid file")
	ErrUnexpectedHCLBody          = errors.New("unexpected HCL body type")
	ErrFileFunctionUnavailable    = errors.New("file function is unavailable")
	ErrReadDefaultsFile           = errors.New("cannot read defaults file")
	ErrReadValuesSchemaFile       = errors.New("cannot read values schema file")
	ErrExtractLocals              = errors.New("failed to extract locals")
	ErrEvaluateHCLExpression      = errors.New("failed to evaluate HCL expression")
	ErrReadPackageDependencies    = errors.New("failed to read depends_on")
	ErrInvalidPackageDependencies = errors.New("invalid package dependencies")
	ErrInvalidPackageReference    = errors.New("invalid package reference")
	ErrReadConfigFile             = errors.New("cannot read config file")
	ErrParseConfig                = errors.New("failed to parse config HCL")
	ErrDecodeConfig               = errors.New("failed to decode config")
	ErrReadVariables              = errors.New("failed to read variables")
	ErrEvaluateVariables          = errors.New("failed to evaluate variables")
	ErrConvertVariables           = errors.New("failed to convert variables")
	ErrInvalidVariables           = errors.New("invalid variables")
	ErrUnsupportedVariableType    = errors.New("unsupported variable type")
	ErrParseDefaults              = errors.New("failed to parse defaults HCL")
	ErrInvalidDefaults            = errors.New("invalid defaults file")
	ErrUnknownPackageDependency   = errors.New("unknown package dependency")
	ErrDependencyCycle            = errors.New("dependency cycle detected")
	ErrPackageNotInBundle         = errors.New("package is not in the bundle")
	ErrUnknownPackages            = errors.New("unknown packages")
	ErrBuildDependencyGraph       = errors.New("failed to build dependency graph")
)

var (
	errInvalidValuesSchemaJSON          = errors.New("decoding values schema: expected one valid JSON document")
	errUnsupportedValuesSchemaDraft     = errors.New("values schema $schema must declare JSON Schema draft-07")
	errUnsupportedValuesSchemaReference = errors.New("unsupported reference keyword in bundle values schema")
)

var (
	_ error = (*EmptyParameterError)(nil)
	_ error = (*LocalsBlockError)(nil)
	_ error = (*LocalsAttributeError)(nil)
	_ error = (*DuplicateLocalError)(nil)
	_ error = (*CyclicLocalDependencyError)(nil)
	_ error = (*UndefinedLocalDependencyError)(nil)
	_ error = (*LocalEvaluationError)(nil)
)

type EmptyParameterError struct{ Name string }

func (e EmptyParameterError) Error() string {
	return fmt.Sprintf("%s must not be empty", e.Name)
}

// LocalsBlockError is a generic error when unable to parse the locals blocks
type LocalsBlockError struct {
	Diagnostic *HCLDiagnosticError
}

func (e *LocalsBlockError) Error() string {
	return fmt.Sprintf("failed to read locals block: %s", e.Diagnostic.Error())
}

func (e *LocalsBlockError) Unwrap() error { return e.Diagnostic }

// LocalsAttributeError occurs when there is a syntactical error and a local variable is unable to be parsed
type LocalsAttributeError struct {
	Diagnostic *HCLDiagnosticError
}

func (e *LocalsAttributeError) Error() string {
	return fmt.Sprintf("failed to read locals attributes: %s", e.Diagnostic.Error())
}

func (e *LocalsAttributeError) Unwrap() error { return e.Diagnostic }

// DuplicateLocalError occurs when a local variable is declared twice in a single evaluation context
type DuplicateLocalError struct {
	Name      string
	Existing  hcl.Range
	Duplicate hcl.Range
}

func (e *DuplicateLocalError) Error() string {
	return fmt.Sprintf(
		"local.%s is already defined at %s and cannot be redefined at %s",
		e.Name,
		e.Existing,
		e.Duplicate,
	)
}

// CyclicLocalDependencyError occurs when 2 or more variables reference each other resulting in a dependency cycle
type CyclicLocalDependencyError struct {
	Cycle []string
}

func (e *CyclicLocalDependencyError) Error() string {
	return fmt.Sprintf("cyclic local dependency: %s", strings.Join(e.Cycle, " -> "))
}

// UndefinedLocalDependencyError occurs when an undefined local variable is referenced
type UndefinedLocalDependencyError struct {
	Name string
	// Position the missing variable was referenced at
	Position hcl.Range
}

func (e *UndefinedLocalDependencyError) Error() string {
	return fmt.Sprintf("undefined local dependency: %s referenced at %s", e.Name, e.Position)
}

// LocalEvaluationError occurs when a local variable is unable to be evaluated such as a call to file() with a file
// that does not exist
type LocalEvaluationError struct {
	Name       string
	Diagnostic *HCLDiagnosticError
}

func (e *LocalEvaluationError) Error() string {
	return fmt.Sprintf("failed to evaluate local %q: %s", e.Name, e.Diagnostic.Error())
}

func (e *LocalEvaluationError) Unwrap() error { return e.Diagnostic }

// HCLDiagnosticError identifies an invalid HCL expression without retaining its source or evaluation context.
// Line and Column use HCL coordinates; Byte is the zero-based source offset.
type HCLDiagnosticError struct {
	Line, Column, Byte int
	reason             string
	cause              error
}

func (e *HCLDiagnosticError) Error() string {
	return fmt.Sprintf("%s at line %d, column %d", e.reason, e.Line, e.Column)
}

// Message returns the sanitized diagnostic without its source position.
func (e *HCLDiagnosticError) Message() string { return e.reason }

func (e *HCLDiagnosticError) Unwrap() error { return e.cause }

// HCLDiagnosticsError contains multiple HCL diagnostics from one document.
type HCLDiagnosticsError struct {
	Diagnostics []*HCLDiagnosticError
}

// NewHCLDiagnosticsError preserves every HCL error diagnostic.
func NewHCLDiagnosticsError(diags hcl.Diagnostics) *HCLDiagnosticsError {
	result := &HCLDiagnosticsError{}
	for _, diagnostic := range diags {
		if diagnostic.Severity == hcl.DiagError {
			result.Diagnostics = append(result.Diagnostics, NewHCLDiagnosticError(hcl.Diagnostics{diagnostic}))
		}
	}
	return result
}

func (e *HCLDiagnosticsError) Error() string {
	messages := make([]string, len(e.Diagnostics))
	for i, diagnostic := range e.Diagnostics {
		messages[i] = diagnostic.Error()
	}
	return strings.Join(messages, "\n")
}

func (e *HCLDiagnosticsError) Unwrap() []error {
	errs := make([]error, len(e.Diagnostics))
	for i, diagnostic := range e.Diagnostics {
		errs[i] = diagnostic
	}
	return errs
}

func newHCLDiagnosticError(pos hcl.Pos, reason string, cause error) *HCLDiagnosticError {
	return &HCLDiagnosticError{Line: pos.Line, Column: pos.Column, Byte: pos.Byte, reason: reason, cause: cause}
}

// NewHCLDiagnosticError keeps a safe category and position from the first HCL error.
func NewHCLDiagnosticError(diags hcl.Diagnostics) *HCLDiagnosticError {
	result := &HCLDiagnosticError{reason: "invalid HCL"}
	for _, d := range diags {
		if d.Severity != hcl.DiagError {
			continue
		}
		if d.Subject != nil {
			result.Line, result.Column, result.Byte = d.Subject.Start.Line, d.Subject.Start.Column, d.Subject.Start.Byte
		}
		switch d.Summary {
		case "Missing required argument", "Unsupported argument", "Unsupported block type":
			// HCL constructs these details solely from schema names and suggestions.
			result.reason = d.Detail
		case "Unsuitable value type", "Call to unknown function", "Invalid function argument", "Error in function call", "Unsupported attribute":
			result.reason = d.Summary
		}
		if call, ok := hcl.DiagnosticExtra[hclsyntax.FunctionCallDiagExtra](d); ok {
			for _, cause := range []error{os.ErrNotExist, os.ErrPermission, ErrInvalidFile, ErrReadFile} {
				if errors.Is(call.FunctionCallError(), cause) {
					result.reason, result.cause = cause.Error(), cause
					break
				}
			}
		}
		break
	}
	return result
}

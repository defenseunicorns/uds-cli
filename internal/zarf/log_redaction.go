// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package zarf

import (
	"context"
	"fmt"
	"io"
	"log"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1alpha1" //nolint:staticcheck // Legacy built-in templates expose cluster credentials.
)

// backendLogRedactor snapshots marked values before deployment hooks can change them.
type backendLogRedactor struct {
	secrets  []string
	prepared map[string][]string
}

// Run shares log redaction across deployments but masks errors with this call's secrets.
func (r backendLogRedactor) Run(marks map[string]bool, pkg api.Package, overrides map[string]string, deploy func() error) error {
	for name, values := range r.prepared {
		if marks[name] {
			r.secrets = append(r.secrets, values...)
		}
	}
	unknown := hasRuntimeSecrets(pkg)
	for _, variable := range pkg.Variables { //nolint:staticcheck // v1alpha1 packages can mark their own variables sensitive.
		if !variable.Sensitive {
			continue
		}
		// Zarf reads file contents during templating, after we build the mask.
		unknown = unknown || variable.Type == api.FileVariableType
		name := strings.ToUpper(variable.Name)
		matched := false
		// Zarf uppercases each key. Case collisions can resolve in either order.
		for key, value := range overrides {
			if strings.ToUpper(key) == name {
				matched = true
				r.secrets = append(r.secrets, value)
			}
		}
		if !matched && variable.Default != "" {
			r.secrets = append(r.secrets, variable.Default)
		}
	}
	defer redactStandardLogs(r.secrets)()
	if err := deploy(); err != nil {
		cause := redactError(err, ErrDeployPackage)
		if unknown {
			return cause
		}
		return deployError{
			detail: redact.Text(r.secrets).Replace(err.Error()),
			cause:  cause,
		}
	}
	return nil
}

// Zarf retains cluster state from the first component that requires it.
func hasRuntimeSecrets(pkg api.Package) bool {
	legacy := pkg.GetAPIVersion() == v1alpha1.APIVersion
	hasState := false
	for _, component := range pkg.Components {
		hasState = hasState || component.RequiresCluster()
		if hasState && len(component.StateAccess) > 0 {
			return true
		}
		builtins := legacy && hasState
		if builtins && (len(component.Charts) > 0 || len(component.Manifests) > 0 || len(component.Files) > 0) {
			return true
		}
		a := component.Actions.OnDeploy
		for _, phase := range [][]api.Action{a.Before, a.After, a.OnSuccess, a.OnFailure} { //nolint:staticcheck // v1alpha1 supports after actions.
			if builtins && len(phase) > 0 {
				return true
			}
			for _, action := range phase {
				for _, variable := range action.SetVariables { //nolint:staticcheck // v1alpha1 action outputs.
					if variable.Sensitive {
						return true
					}
				}
			}
		}
	}
	return false
}

// Registration must update the saved writer, secrets, and global output together.
// An atomic count alone cannot prevent overlapping calls from replacing each other.
var standardLogRedaction struct {
	sync.Mutex
	active int
	writer io.Writer
	scope  *redact.Scope
}

// redactStandardLogs retains overlapping calls' secrets until the last call finishes.
func redactStandardLogs(secrets []string) func() {
	if len(secrets) == 0 {
		return func() {}
	}
	standardLogRedaction.Lock()
	defer standardLogRedaction.Unlock()
	if standardLogRedaction.active == 0 {
		standardLogRedaction.writer = log.Writer()
		standardLogRedaction.scope = redact.Text(secrets)
		log.SetOutput(redact.Writer(standardLogRedaction.writer, standardLogRedaction.scope))
	} else {
		standardLogRedaction.scope.Add(secrets...)
	}
	standardLogRedaction.active++
	return func() {
		standardLogRedaction.Lock()
		defer standardLogRedaction.Unlock()
		standardLogRedaction.active--
		if standardLogRedaction.active == 0 {
			log.SetOutput(standardLogRedaction.writer)
			standardLogRedaction.writer = nil
			standardLogRedaction.scope = nil
		}
	}
}

func newBackendLogRedactor(ctx context.Context, opts DeployPackageOptions) backendLogRedactor {
	cfg := opts.Config
	r := backendLogRedactor{secrets: redact.FromContext(ctx).Values()}
	r.secrets = append(r.secrets, cfg.Variables.SensitiveValues(cfg.SensitiveVariables)...)
	if opts.PackageDeployHooks.PreDeploy != nil {
		// A hook can mark a variable and mutate its contents after values were rendered.
		r.prepared = make(map[string][]string, len(cfg.Variables))
		for name, value := range cfg.Variables {
			if !cfg.SensitiveVariables[name] {
				r.prepared[name] = collect(nil, value)
			}
		}
	}
	return r
}

func collect(dst []string, value any) []string {
	rv, ok := value.(reflect.Value)
	if !ok {
		rv = reflect.ValueOf(value)
	}

	switch rv.Kind() {
	case reflect.Invalid, reflect.Chan, reflect.Func:
		// Channels and functions are not scalar values to redact.
		return dst

	case reflect.Pointer:
		// Dereference pointers.
		if rv.IsNil() {
			return dst
		}
		return collect(dst, rv.Elem())

	case reflect.Interface:
		// Resolve interfaces to concrete types.
		if rv.IsNil() {
			return dst
		}
		return collect(dst, rv.Elem())

	case reflect.Map, reflect.Slice, reflect.Array:
		for _, v := range rv.Seq2() {
			dst = collect(dst, v)
		}
		return dst

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		// Render integers in base 10.
		if text := strconv.FormatInt(rv.Int(), 10); text != "" {
			return append(dst, text)
		}
		return dst

	case reflect.Uint, reflect.Uint8,
		reflect.Uint16, reflect.Uint32,
		reflect.Uint64, reflect.Uintptr:
		// Render unsigned integers in base 10.
		text := strconv.FormatUint(rv.Uint(), 10)
		if text != "" {
			dst = append(dst, text)
		}
		return dst

	case reflect.Float32, reflect.Float64:
		// Render floats in scientific notation.
		text := fmt.Sprint(rv.Interface())
		if text != "" {
			dst = append(dst, text)
		}

		// Also render floats in fixed-point notation.
		if v := strconv.FormatFloat(rv.Float(), 'f', -1, rv.Type().Bits()); v != "" && v != text {
			dst = append(dst, v)
		}
		return dst

	case reflect.String:
		if text := rv.String(); text != "" {
			dst = append(dst, text)
		}
		return dst

	default:
		if rv.CanInterface() {
			if text := fmt.Sprint(rv.Interface()); text != "" {
				return append(dst, text)
			}
		}
		return dst
	}
}

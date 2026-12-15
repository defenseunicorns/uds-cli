// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package zarf

import (
	"context"
	"io"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/zarf-dev/zarf/src/api"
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
	unknown := hasSensitiveActionOutputs(pkg)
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

// Zarf stores action outputs in a private runtime map.
func hasSensitiveActionOutputs(pkg api.Package) bool {
	for _, component := range pkg.Components {
		a := component.Actions.OnDeploy
		for _, phase := range [][]api.Action{a.Before, a.After, a.OnSuccess, a.OnFailure} { //nolint:staticcheck // v1alpha1 supports after actions.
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
	active  int
	writer  io.Writer
	secrets map[string]struct{}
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
		standardLogRedaction.secrets = make(map[string]struct{})
	}
	standardLogRedaction.active++
	previous := len(standardLogRedaction.secrets)
	for _, secret := range secrets {
		standardLogRedaction.secrets[secret] = struct{}{}
	}
	// Write must not take our mutex: log holds its output lock while calling it,
	// and SetOutput takes that same lock while we hold this mutex.
	if len(standardLogRedaction.secrets) != previous {
		log.SetOutput(redact.Writer(standardLogRedaction.writer, redact.Text(slices.Collect(maps.Keys(standardLogRedaction.secrets)))))
	}
	return func() {
		standardLogRedaction.Lock()
		defer standardLogRedaction.Unlock()
		standardLogRedaction.active--
		if standardLogRedaction.active == 0 {
			log.SetOutput(standardLogRedaction.writer)
			standardLogRedaction.writer = nil
			standardLogRedaction.secrets = nil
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
				r.prepared[name] = bundleinternal.AppendScalarValues(nil, value)
			}
		}
	}
	return r
}

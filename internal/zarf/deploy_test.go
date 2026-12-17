// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package zarf

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/defenseunicorns/uds-cli/pkg/bundle/spec"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1alpha1" //nolint:staticcheck // Exercise component filtering for supported v1alpha1 packages.
	zarflogger "github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/packager"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/state"
	helmutil "helm.sh/helm/v4/pkg/chart/common/util"
)

type stagingRetryLoader struct {
	stagingRoot             string
	errs                    []error
	stagedDirs              []string
	firstRemovedBeforeRetry bool
}

func (l *stagingRetryLoader) PackageStagingRoot(context.Context) string {
	return l.stagingRoot
}

func (l *stagingRetryLoader) LoadPackageLayout(_ context.Context, _ *spec.Package, dstDir string, _ LoadOptions) (*PackageLayoutLoadResult, error) {
	l.stagedDirs = append(l.stagedDirs, dstDir)
	if len(l.stagedDirs) == 2 {
		_, err := os.Stat(l.stagedDirs[0])
		l.firstRemovedBeforeRetry = os.IsNotExist(err)
	}
	return nil, l.errs[len(l.stagedDirs)-1]
}

func TestIsRetryableStagingError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "no space", err: syscall.ENOSPC, want: true},
		{name: "quota exceeded", err: fmt.Errorf("copying layer: %w", syscall.EDQUOT), want: true},
		{name: "permission denied", err: fs.ErrPermission, want: false},
		{name: "read-only filesystem", err: syscall.EROFS, want: false},
		{name: "cross-device link", err: syscall.EXDEV, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isRetryableStagingError(tt.err))
		})
	}
}

func TestZarfDeployer_DeployPackage_StagingRetry(t *testing.T) {
	tests := []struct {
		name       string
		loadErrors []error
		wantCalls  int
	}{
		{
			name:       "retries storage exhaustion in configured temp directory",
			loadErrors: []error{syscall.ENOSPC, errors.New("fallback staging failed")},
			wantCalls:  2,
		},
		{
			name:       "does not retry non-storage error",
			loadErrors: []error{fs.ErrPermission},
			wantCalls:  1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			colocatedDir := t.TempDir()
			fallbackDir := t.TempDir()
			loader := &stagingRetryLoader{stagingRoot: colocatedDir, errs: tt.loadErrors}
			deployer := NewZarfDeployer(iostreams.IOStreams{}, loader)
			config := newDeployTestConfig(1)
			config.Options.TmpDir = fallbackDir

			err := deployer.DeployPackage(t.Context(), &spec.Package{Name: "test"}, DeployPackageOptions{
				Config:    config,
				BundleDir: t.TempDir(),
			})
			require.Error(t, err)
			require.Len(t, loader.stagedDirs, tt.wantCalls)
			assert.DirExists(t, colocatedDir)
			for _, stagedDir := range loader.stagedDirs {
				assert.NoDirExists(t, stagedDir)
			}
			if tt.wantCalls == 2 {
				assert.True(t, loader.firstRemovedBeforeRetry)
				assert.Equal(t, fallbackDir, filepath.Dir(loader.stagedDirs[1]))
			}
		})
	}
}

// writeTempYAML writes YAML content to a temporary test file.
func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "values-*.yaml")
	if err != nil {
		t.Fatalf("failed to create temp YAML file: %v", err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("failed to write temp YAML file: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("failed to close temp YAML file: %v", err)
	}
	return f.Name()
}

func TestDeployBundleRejectsNilBundle(t *testing.T) {
	_, err := NewZarfDeployer(iostreams.IOStreams{}, nil).DeployBundle(t.Context(), nil, DeployOptions{Config: validValidationConfig()})
	require.Error(t, err)
	var parameterErr NilParameterError
	require.ErrorAs(t, err, &parameterErr)
	assert.Equal(t, "bundle", parameterErr.Name)
}

func TestResolveValuesFiles(t *testing.T) {
	tests := []struct {
		name      string
		files     []string
		bundleDir string
		want      []string
	}{
		{
			name:      "all relative paths",
			files:     []string{"values/a.yaml", "values/b.yaml"},
			bundleDir: "/bundle",
			want:      []string{"/bundle/values/a.yaml", "/bundle/values/b.yaml"},
		},
		{
			name:      "all absolute paths unchanged",
			files:     []string{"/abs/a.yaml", "/abs/b.yaml"},
			bundleDir: "/bundle",
			want:      []string{"/abs/a.yaml", "/abs/b.yaml"},
		},
		{
			name:      "mixed relative and absolute",
			files:     []string{"rel.yaml", "/abs.yaml"},
			bundleDir: "/bundle",
			want:      []string{"/bundle/rel.yaml", "/abs.yaml"},
		},
		{
			name:      "empty file list",
			files:     []string{},
			bundleDir: "/bundle",
			want:      []string{},
		},
		{
			name:      "nil file list",
			files:     nil,
			bundleDir: "/bundle",
			want:      nil,
		},
		{
			name:      "dot-relative path cleaned",
			files:     []string{"./values/a.yaml"},
			bundleDir: "/bundle",
			want:      []string{"/bundle/values/a.yaml"},
		},
		{
			name:      "parent traversal resolved",
			files:     []string{"../sibling/a.yaml"},
			bundleDir: "/bundle/sub",
			want:      []string{"/bundle/sibling/a.yaml"},
		},
		{
			name:      "empty bundleDir leaves relative path as-is",
			files:     []string{"a.yaml"},
			bundleDir: "",
			want:      []string{"a.yaml"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveValuesFiles(tt.files, tt.bundleDir)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTemplateValuesFiles(t *testing.T) {
	tests := []struct {
		name         string
		fileContents []string // one entry per file
		vars         bundleinternal.Variables
		wantErr      error
		wantOutputs  []string // expected rendered content per file
		wantSameRef  bool     // true when nil vars → paths must equal input paths
	}{
		{
			name:         "nil vars returns original paths",
			fileContents: []string{"host: static-value"},
			vars:         nil,
			wantOutputs:  []string{"host: static-value"},
			wantSameRef:  true,
		},
		{
			name:         "top-level string variable",
			fileContents: []string{"host: {{ .vars.domain }}"},
			vars:         bundleinternal.Variables{"domain": "uds.dev"},
			wantOutputs:  []string{"host: uds.dev"},
		},
		{
			name:         "nested variable access",
			fileContents: []string{"enabled: {{ .vars.logging.enabled }}"},
			vars:         bundleinternal.Variables{"logging": bundleinternal.Variables{"enabled": true}},
			wantOutputs:  []string{"enabled: true"},
		},
		{
			name:         "numeric variable rendered as string",
			fileContents: []string{"replicas: {{ .vars.replicas }}"},
			vars:         bundleinternal.Variables{"replicas": float64(3)},
			wantOutputs:  []string{"replicas: 3"},
		},
		{
			name:         "bool variable rendered as string",
			fileContents: []string{"enabled: {{ .vars.flag }}"},
			vars:         bundleinternal.Variables{"flag": true},
			wantOutputs:  []string{"enabled: true"},
		},
		{
			name:         "no markers with non-nil vars",
			fileContents: []string{"static: value\nother: key"},
			vars:         bundleinternal.Variables{"k": "v"},
			wantOutputs:  []string{"static: value\nother: key"},
		},
		{
			name:         "empty file",
			fileContents: []string{""},
			vars:         bundleinternal.Variables{"k": "v"},
			wantOutputs:  []string{""},
		},
		{
			name:         "multiple files all rendered",
			fileContents: []string{"a: {{ .vars.x }}", "b: {{ .vars.x }}"},
			vars:         bundleinternal.Variables{"x": "hello"},
			wantOutputs:  []string{"a: hello", "b: hello"},
		},
		{
			name:         "second file has missing variable",
			fileContents: []string{"a: {{ .vars.x }}", "b: {{ .vars.missing }}"},
			vars:         bundleinternal.Variables{"x": "ok"},
			wantErr:      ErrRenderValues,
		},
		{
			name:         "missing variable key",
			fileContents: []string{"host: {{ .vars.undefined }}"},
			vars:         bundleinternal.Variables{},
			wantErr:      ErrRenderValues,
		},
		{
			name:         "missing nested key",
			fileContents: []string{"x: {{ .vars.a.missing }}"},
			vars:         bundleinternal.Variables{"a": bundleinternal.Variables{"present": "yes"}},
			wantErr:      ErrRenderValues,
		},
		{
			name:         "invalid template syntax",
			fileContents: []string{"x: {{ .vars. }}"},
			vars:         bundleinternal.Variables{"k": "v"},
			wantErr:      ErrParseValuesTemplate,
		},
		{
			name:         "empty vars map with marker",
			fileContents: []string{"x: {{ .vars.k }}"},
			vars:         bundleinternal.Variables{},
			wantErr:      ErrRenderValues,
		},
		{
			name: "range over list of objects",
			fileContents: []string{
				"service:\n  ports:\n{{- range .vars.ports }}\n    - name: {{ .name }}\n      port: {{ .port }}\n{{- end }}",
			},
			vars: bundleinternal.Variables{"ports": []any{
				bundleinternal.Variables{"name": "a", "port": float64(80)},
				bundleinternal.Variables{"name": "b", "port": float64(90)},
			}},
			wantOutputs: []string{
				"service:\n  ports:\n    - name: a\n      port: 80\n    - name: b\n      port: 90",
			},
		},
		{
			name: "range over list of objects with nested map",
			fileContents: []string{
				"keycloak:\n  extraVolumes:\n{{- range .vars.vols }}\n    - name: {{ .name }}\n      secret:\n        secretName: {{ .secret.secretName }}\n{{- end }}",
			},
			vars: bundleinternal.Variables{"vols": []any{
				bundleinternal.Variables{"name": "tls-certs", "secret": bundleinternal.Variables{"secretName": "kc-tls"}},
			}},
			wantOutputs: []string{
				"keycloak:\n  extraVolumes:\n    - name: tls-certs\n      secret:\n        secretName: kc-tls",
			},
		},
		{
			name:         "if guard around optional list",
			fileContents: []string{"obj:\n{{- if .vars.tags }}\n  tags:\n{{- range .vars.tags }}\n    - {{ . }}\n{{- end }}\n{{- end }}"},
			vars:         bundleinternal.Variables{"tags": []any{"prod", "logs"}},
			wantOutputs:  []string{"obj:\n  tags:\n    - prod\n    - logs"},
		},
		{
			name:         "with scope over nested map",
			fileContents: []string{"{{- with .vars.db }}host: {{ .host }}\nport: {{ .port }}{{- end }}"},
			vars:         bundleinternal.Variables{"db": bundleinternal.Variables{"host": "localhost", "port": float64(5432)}},
			wantOutputs:  []string{"host: localhost\nport: 5432"},
		},
		{
			name:         "env helper is undefined",
			fileContents: []string{"x: {{ env \"PATH\" }}"},
			vars:         bundleinternal.Variables{"k": "v"},
			wantErr:      ErrParseValuesTemplate,
		},
		{
			name:         "default helper is undefined",
			fileContents: []string{"x: {{ default \"fallback\" .vars.present }}"},
			vars:         bundleinternal.Variables{"present": "yes"},
			wantErr:      ErrParseValuesTemplate,
		},
		{
			name:         "toYaml helper is undefined",
			fileContents: []string{"x: {{ toYaml .vars.x }}"},
			vars:         bundleinternal.Variables{"x": "y"},
			wantErr:      ErrParseValuesTemplate,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var inputPaths []string
			for _, content := range tt.fileContents {
				inputPaths = append(inputPaths, writeTempYAML(t, content))
			}

			outPaths, err := templateValuesFiles(t.Context(), inputPaths, tt.vars, t.TempDir())

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), filepath.Base(inputPaths[len(inputPaths)-1]))
				return
			}
			if !tt.wantSameRef && tt.wantOutputs == nil {
				// error case with empty wantErr: any error is acceptable
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, outPaths, len(tt.fileContents))

			if tt.wantSameRef {
				assert.Equal(t, inputPaths, outPaths)
				return
			}

			for i, wantContent := range tt.wantOutputs {
				assert.True(t, strings.HasSuffix(outPaths[i], ".yaml"),
					"temp file must have .yaml extension, got: %s", outPaths[i])
				got, err := os.ReadFile(outPaths[i])
				require.NoError(t, err)
				assert.Equal(t, wantContent, string(got))
			}
		})
	}
}

func TestPrepareValuesAndVariables(t *testing.T) {
	t.Run("scalars produce flattened SetVariables", func(t *testing.T) {
		dir := t.TempDir()
		valuesPath := writeTempYAML(t, "host: {{ .vars.domain }}")

		d := NewZarfDeployer(iostreams.IOStreams{}, nil)
		pkg := &spec.Package{Name: "p", ValuesFiles: []string{valuesPath}}
		opts := DeployPackageOptions{
			Config: &UDSBundleConfig{
				Options:   &bundleinternal.ConfigOptions{TmpDir: dir},
				Variables: bundleinternal.Variables{"domain": "uds.dev"},
			},
		}

		_, setVars, err := d.prepareValuesAndVariables(t.Context(), iostreams.IOStreams{}, pkg, opts)
		require.NoError(t, err)
		assert.Equal(t, "uds.dev", setVars["DOMAIN"])
	})

	t.Run("collection variable skipped from SetVariables, passed via values file", func(t *testing.T) {
		dir := t.TempDir()
		// values file uses range so it can iterate over the nested list variable
		valuesPath := writeTempYAML(t,
			"ports:\n{{- range .vars.ports }}\n  - {{ .name }}\n{{- end }}",
		)

		d := NewZarfDeployer(iostreams.IOStreams{}, nil)
		pkg := &spec.Package{Name: "p", ValuesFiles: []string{valuesPath}}
		opts := DeployPackageOptions{
			Config: &UDSBundleConfig{
				Options: &bundleinternal.ConfigOptions{TmpDir: dir},
				Variables: bundleinternal.Variables{"ports": []any{
					bundleinternal.Variables{"name": "a"},
					bundleinternal.Variables{"name": "b"},
				}},
			},
		}

		_, setVars, err := d.prepareValuesAndVariables(t.Context(), iostreams.IOStreams{}, pkg, opts)
		require.NoError(t, err)
		// Complex types are skipped from Flatten and must flow through values_files
		assert.NotContains(t, setVars, "PORTS")
	})

	t.Run("no values files, only variables", func(t *testing.T) {
		d := NewZarfDeployer(iostreams.IOStreams{}, nil)
		pkg := &spec.Package{Name: "p"}
		opts := DeployPackageOptions{
			Config: &UDSBundleConfig{
				Options:   &bundleinternal.ConfigOptions{},
				Variables: bundleinternal.Variables{"x": "y"},
			},
		}

		zv, setVars, err := d.prepareValuesAndVariables(t.Context(), iostreams.IOStreams{}, pkg, opts)
		require.NoError(t, err)
		assert.Nil(t, zv)
		assert.Equal(t, "y", setVars["X"])
	})

	t.Run("non-scalar variables silently skipped in Flatten", func(t *testing.T) {
		d := NewZarfDeployer(iostreams.IOStreams{}, nil)
		pkg := &spec.Package{Name: "p"}
		opts := DeployPackageOptions{
			Config: &UDSBundleConfig{
				Options: &bundleinternal.ConfigOptions{},
				// chan is a non-scalar, synthetic type; never produced by HCL parser
				// Flatten silently skips non-scalars instead of erroring
				Variables: bundleinternal.Variables{"k": []any{make(chan int)}},
			},
		}

		_, setVars, err := d.prepareValuesAndVariables(t.Context(), iostreams.IOStreams{}, pkg, opts)
		require.NoError(t, err)
		// Non-scalar "k" is omitted from setVars
		assert.NotContains(t, setVars, "K")
	})

	t.Run("template error wraps with package name", func(t *testing.T) {
		dir := t.TempDir()
		valuesPath := writeTempYAML(t, "x: {{ .vars.missing }}")

		d := NewZarfDeployer(iostreams.IOStreams{}, nil)
		pkg := &spec.Package{Name: "broken", ValuesFiles: []string{valuesPath}}
		opts := DeployPackageOptions{
			Config: &UDSBundleConfig{
				Options:   &bundleinternal.ConfigOptions{TmpDir: dir},
				Variables: bundleinternal.Variables{"present": "yes"},
			},
		}

		_, _, err := d.prepareValuesAndVariables(t.Context(), iostreams.IOStreams{}, pkg, opts)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `"broken"`)
		assert.Contains(t, err.Error(), "failed to template")
	})
}

func TestZarfDeployer_DeployPackage_InvalidSource(t *testing.T) {
	tests := []struct {
		name   string
		source string
	}{
		{
			name:   "nonexistent local tarball",
			source: "/path/to/package.tar.zst",
		},
		{
			name:   "empty source",
			source: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := &bytes.Buffer{}
			deployer := NewZarfDeployer(iostreams.New(nil, nil, out), nil)

			pkg := &spec.Package{
				Name:   "test-pkg",
				Source: tt.source,
			}

			err := deployer.DeployPackage(t.Context(), pkg, DeployPackageOptions{
				Config:    newDeployTestConfig(1),
				BundleDir: t.TempDir(),
			})
			require.ErrorContains(t, err, "failed to load package")
		})
	}
}

func TestNewZarfDeployer(t *testing.T) {
	errOut := &bytes.Buffer{}

	deployer := NewZarfDeployer(iostreams.New(nil, nil, errOut), nil)

	assert.NotNil(t, deployer)
	assert.NotNil(t, deployer.streams.ErrOut())
	// ErrOut() returns the synchronized writer; verify writes reach the underlying buffer.
	_, _ = fmt.Fprint(deployer.streams.ErrOut(), "hello")
	assert.Equal(t, "hello", errOut.String())
}

func TestBuildComponentFilter(t *testing.T) {
	requiredTrue := true
	requiredFalse := false

	// Helper to extract component names from filter result
	componentNames := func(components []api.Component) []string {
		names := make([]string, len(components))
		for i, c := range components {
			names[i] = c.Name
		}
		return names
	}

	tests := []struct {
		name               string
		optionalComponents []string
		zarfComponents     []v1alpha1.ZarfComponent
		wantNames          []string
		wantErr            bool
	}{
		{
			name:               "empty list excludes optional components",
			optionalComponents: []string{},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "default-comp", Default: true},
				{Name: "optional-comp"},
			},
			wantNames: []string{"required-comp", "default-comp"},
		},
		{
			name:               "nil list excludes optional components",
			optionalComponents: nil,
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "optional-comp"},
			},
			wantNames: []string{"required-comp"},
		},
		{
			name:               "explicit include adds optional component",
			optionalComponents: []string{"optional-comp"},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "optional-comp"},
			},
			wantNames: []string{"required-comp", "optional-comp"},
		},
		{
			name:               "dash prefix excludes a default component",
			optionalComponents: []string{"-default-comp"},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "default-comp", Default: true},
			},
			wantNames: []string{"required-comp"},
		},
		{
			name:               "required components always included regardless of exclusion",
			optionalComponents: []string{"-required-comp"},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
			},
			wantNames: []string{"required-comp"},
		},
		{
			name:               "mix of includes and excludes",
			optionalComponents: []string{"opt-a", "-opt-b"},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "opt-a"},
				{Name: "opt-b", Default: true},
			},
			wantNames: []string{"required-comp", "opt-a"},
		},
		{
			name:               "later wildcard includes previously excluded optional component",
			optionalComponents: []string{"-opt-a", "*"},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "opt-a"},
			},
			wantNames: []string{"required-comp", "opt-a"},
		},
		{
			name:               "later exclusion overrides wildcard",
			optionalComponents: []string{"*", "-opt-a"},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "opt-a"},
			},
			wantNames: []string{"required-comp"},
		},
		{
			name:               "explicitly-false required treated as optional",
			optionalComponents: []string{},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "required-comp", Required: &requiredTrue},
				{Name: "not-required-comp", Required: &requiredFalse},
			},
			wantNames: []string{"required-comp"},
		},
		{
			name:               "all required components included with empty list",
			optionalComponents: []string{},
			zarfComponents: []v1alpha1.ZarfComponent{
				{Name: "req-a", Required: &requiredTrue},
				{Name: "req-b", Required: &requiredTrue},
				{Name: "opt-a"},
			},
			wantNames: []string{"req-a", "req-b"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filter := BuildComponentFilter(tt.optionalComponents)

			pkg := v1alpha1.ZarfPackage{
				Components: tt.zarfComponents,
			}

			selectedDefinition, err := filters.Apply(convert.PackageFromV1alpha1(pkg), filter) //nolint:staticcheck // Convert the v1alpha1 fixture for canonical filtering.
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantNames, componentNames(selectedDefinition.Components))
		})
	}
}

func TestDeployPackageVariablesFollowPackageAPIVersion(t *testing.T) {
	for _, apiVersion := range []string{"zarf.dev/v1alpha1", "zarf.dev/v1beta1"} {
		t.Run(apiVersion, func(t *testing.T) {
			pkgDir := t.TempDir()
			writeMinimalZarfPackage(t, pkgDir, "app")
			if apiVersion == "zarf.dev/v1beta1" {
				definition := "apiVersion: zarf.dev/v1beta1\nkind: ZarfPackageConfig\nmetadata:\n  name: app\n  version: 1.0.0\nbuild:\n  architecture: amd64\n  aggregateChecksum: " + emptySHA256 + "\ncomponents: []\n"
				require.NoError(t, os.WriteFile(filepath.Join(pkgDir, layout.ZarfYAML), []byte(definition), 0o600))
			}
			valuesFile := writeTempYAML(t, "domain: '{{ .vars.domain }}'\n")
			config := newDeployTestConfig(1)
			config.Variables = bundleinternal.Variables{"domain": "example.test"}
			called := false
			err := NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{
				Name: "app", Source: pkgDir, ValuesFiles: []string{valuesFile},
			}, DeployPackageOptions{
				Config:    config,
				BundleDir: t.TempDir(),
				ClusterDeployFn: func(_ context.Context, l *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
					called = true
					assert.Equal(t, "example.test", opts.Values["domain"])
					if apiVersion == "zarf.dev/v1beta1" {
						assert.Empty(t, opts.SetVariables)
					} else {
						assert.Equal(t, map[string]string{"DOMAIN": "example.test"}, opts.SetVariables)
					}
					return opts.Validate(l.Definition())
				},
			})
			require.NoError(t, err)
			assert.True(t, called)
		})
	}
}

func TestDeployPackagePassesArchitectureOverrideToZarf(t *testing.T) {
	pkgDir := t.TempDir()
	writeMinimalZarfPackage(t, pkgDir, "app")

	for _, skip := range []bool{false, true} {
		called := false
		config := newDeployTestConfig(1)
		config.Options.SkipArchitectureCheck = skip
		config.Options.ZarfInit = &bundleinternal.ZarfInitOptions{AgentMutationPolicy: "labeled"}
		err := NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{Name: "app", Source: pkgDir}, DeployPackageOptions{
			Config:    config,
			BundleDir: t.TempDir(),
			ClusterDeployFn: func(_ context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
				called = true
				assert.Equal(t, skip, opts.SkipArchitectureCheck)
				assert.Empty(t, opts.AgentMutationPolicy)
				assert.Empty(t, opts.RegistryInfo)
				assert.Empty(t, opts.GitServer)
				assert.Nil(t, opts.AgentTLS)
				return nil
			},
		})

		require.NoError(t, err)
		assert.True(t, called)
	}
}

func TestDeployPackagePassesTimeoutAndRetriesToZarf(t *testing.T) {
	pkgDir := t.TempDir()
	writeMinimalZarfPackage(t, pkgDir, "app")

	called := false
	err := NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{Name: "app", Source: pkgDir}, DeployPackageOptions{
		Config:      newDeployTestConfig(1),
		BundleDir:   t.TempDir(),
		ZarfTimeout: 2 * time.Minute,
		ZarfRetries: 1,
		ClusterDeployFn: func(_ context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
			called = true
			assert.Equal(t, 2*time.Minute, opts.Timeout)
			assert.Equal(t, 1, opts.Retries)
			return nil
		},
	})

	require.NoError(t, err)
	assert.True(t, called)
}

func TestApplyZarfInitOptions(t *testing.T) {
	deployOpts := &packager.DeployOptions{}
	applyZarfInitOptions(deployOpts, &bundleinternal.ZarfInitOptions{
		RegistryURL:          "registry.example.com",
		RegistryMode:         "external",
		RegistryPushUsername: "registry-push",
		RegistryPushPassword: "registry-push-password",
		RegistryPullUsername: "registry-pull",
		RegistryPullPassword: "registry-pull-password",
		GitURL:               "https://git.example.com",
		GitPushUsername:      "git-push",
		GitPushPassword:      "git-push-password",
		GitPullUsername:      "git-pull",
		GitPullPassword:      "git-pull-password",
		AgentMutationPolicy:  "labeled",
		AgentTLSCA:           "ca",
		AgentTLSCert:         "cert",
		AgentTLSKey:          "key",
	})

	assert.Equal(t, "registry.example.com", deployOpts.RegistryInfo.Address)
	// Leaving the mode unset preserves the saved mode on re-init, while
	// Zarf's bootstrap defaults still infer external mode from the address.
	assert.Empty(t, deployOpts.RegistryInfo.RegistryMode)
	bootstrapRegistry := deployOpts.RegistryInfo
	require.NoError(t, bootstrapRegistry.FillInEmptyValues(state.IPFamilyIPv4))
	assert.Equal(t, state.RegistryModeExternal, bootstrapRegistry.RegistryMode)
	assert.Equal(t, "registry-push", deployOpts.RegistryInfo.PushUsername)
	assert.Equal(t, "registry-push-password", deployOpts.RegistryInfo.PushPassword)
	assert.Equal(t, "registry-pull", deployOpts.RegistryInfo.PullUsername)
	assert.Equal(t, "registry-pull-password", deployOpts.RegistryInfo.PullPassword)
	assert.Equal(t, "https://git.example.com", deployOpts.GitServer.Address)
	assert.Equal(t, "git-push", deployOpts.GitServer.PushUsername)
	assert.Equal(t, "git-push-password", deployOpts.GitServer.PushPassword)
	assert.Equal(t, "git-pull", deployOpts.GitServer.PullUsername)
	assert.Equal(t, "git-pull-password", deployOpts.GitServer.PullPassword)
	assert.Equal(t, state.MutationPolicyLabeled, deployOpts.AgentMutationPolicy)
	assert.Equal(t, &pki.GeneratedPKI{CA: []byte("ca"), Cert: []byte("cert"), Key: []byte("key")}, deployOpts.AgentTLS)
}

func TestApplyZarfInitOptionsInternalRegistry(t *testing.T) {
	for _, mode := range []state.RegistryMode{state.RegistryModeNodePort, state.RegistryModeProxy} {
		t.Run(string(mode), func(t *testing.T) {
			var deployOpts packager.DeployOptions
			applyZarfInitOptions(&deployOpts, &bundleinternal.ZarfInitOptions{
				RegistryMode:   string(mode),
				RegistryPort:   31999,
				RegistrySecret: "registry-secret",
				InjectorImage:  "injector:v1",
				InjectorPort:   31998,
			})
			assert.Equal(t, mode, deployOpts.RegistryInfo.RegistryMode)
			assert.Equal(t, 31999, deployOpts.RegistryInfo.Port)
			assert.Equal(t, "registry-secret", deployOpts.RegistryInfo.Secret)
			assert.Equal(t, "injector:v1", deployOpts.InjectorImage)
			assert.Equal(t, 31998, deployOpts.InjectorPort)
		})
	}
}

func TestDeployPackageSensitiveVariablesSuppressBackendOutput(t *testing.T) {
	var globalLogs bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&globalLogs)
	t.Cleanup(func() { log.SetOutput(previousWriter) })
	const canary = "sensitive-canary-value"
	transformedCanary := strings.ToUpper(canary)
	encodedCanary := base64.StdEncoding.EncodeToString([]byte(canary))
	pkgDir := t.TempDir()
	writeMinimalZarfPackage(t, pkgDir, "app")
	valuesPath := writeTempYAML(t, "password: {{ .vars.password }}\ntoken: {{ index .vars.tokens 0 }}")
	var callerLogs, errOut bytes.Buffer
	streams := iostreams.New(nil, nil, &errOut).WithLogger(slog.New(slog.NewJSONHandler(&callerLogs, nil)), nil)
	config := newDeployTestConfig(1)
	tokens := []string{"hook-secret"}
	config.Variables = bundleinternal.Variables{"password": canary, "tokens": tokens}
	config.SensitiveVariables = map[string]bool{"password": true}
	ctx, scope := redact.WithScope(t.Context())
	scope.Add("source-secret")
	clusterCalled := false
	err := NewZarfDeployer(streams, nil).DeployPackage(ctx, &spec.Package{Name: "app", Source: pkgDir, ValuesFiles: []string{valuesPath}}, DeployPackageOptions{
		Config:    config,
		BundleDir: t.TempDir(),
		PackageDeployHooks: PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *layout.PackageLayout, _ *packager.DeployOptions, opts *DeployPackageOptions) error {
			// A hook can add marks but cannot clear them or change already prepared values.
			opts.Config.SensitiveVariables = map[string]bool{"tokens": true}
			tokens[0] = "changed"
			opts.PackageDeployHooks = PackageDeployHooks{}
			return nil
		}},
		ClusterDeployFn: func(ctx context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
			clusterCalled = true
			assert.Equal(t, canary, opts.Values["password"])
			assert.Equal(t, "hook-secret", opts.Values["token"])
			assert.Equal(t, canary, opts.SetVariables["PASSWORD"])
			helmutil.CoalesceTables(map[string]any{"password": map[string]any{}}, map[string]any{"password": canary})
			helmutil.CoalesceTables(map[string]any{"password": canary}, map[string]any{"password": map[string]any{"value": canary}})
			log.Print("password variants: ", encodedCanary, " ", transformedCanary)
			log.Print("ordinary diagnostic")
			zarflogger.From(ctx).Error("backend diagnostic", "password", transformedCanary)
			return fmt.Errorf("backend failure: source-secret: %s: %s: %s: %w", opts.Values["token"], encodedCanary, transformedCanary, errors.New(canary))
		},
	})

	assert.Contains(t, globalLogs.String(), "Ignoring non-table value (***)")
	assert.Contains(t, globalLogs.String(), "cannot overwrite table with non table")
	assert.Contains(t, globalLogs.String(), "ordinary diagnostic")
	assert.Contains(t, globalLogs.String(), "password variants: *** ***")
	assert.Same(t, &globalLogs, log.Writer())
	require.ErrorIs(t, err, ErrDeployPackage)
	assert.True(t, clusterCalled)
	require.ErrorContains(t, err, "backend failure: ***: ***: ***: ***: ***")
	for _, secret := range []string{canary, transformedCanary, encodedCanary, "source-secret", "hook-secret"} {
		assert.NotContains(t, globalLogs.String(), secret)
		assertRedactedErrorTree(t, err, secret)
	}
	assert.NotContains(t, callerLogs.String(), transformedCanary)
	assert.NotContains(t, callerLogs.String(), "backend diagnostic")
	assert.NotContains(t, errOut.String(), transformedCanary)
	assert.Contains(t, callerLogs.String(), "deploying zarf package to cluster")
}

func TestDeployPackageRedactsSensitiveZarfVariables(t *testing.T) {
	dir := t.TempDir()
	writeMinimalZarfPackage(t, dir, "app")
	file, err := os.OpenFile(filepath.Join(dir, layout.ZarfYAML), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = file.WriteString(`variables:
  - {name: TOKEN, sensitive: true, default: default-secret}
  - {name: PASSWORD, sensitive: true, default: overridden}
`)
	require.NoError(t, file.Close())
	require.NoError(t, err)
	config := newDeployTestConfig(1)
	config.Variables = bundleinternal.Variables{"password": "override-secret"}
	err = NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{Name: "app", Source: dir}, DeployPackageOptions{
		Config:    config,
		BundleDir: t.TempDir(),
		ClusterDeployFn: func(_ context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
			return fmt.Errorf("backend failure: default-secret %s overridden", opts.SetVariables["PASSWORD"])
		},
	})
	require.ErrorIs(t, err, ErrDeployPackage)
	require.ErrorContains(t, err, "backend failure: *** *** overridden")
}

func TestDeployPackagePreservesUnmarkedValuesInBackendErrors(t *testing.T) {
	const canary = "unmarked-canary-value"
	transformedCanary := strings.ToUpper(canary)
	pkgDir := t.TempDir()
	writeMinimalZarfPackage(t, pkgDir, "app")
	valuesPath := writeTempYAML(t, "password: {{ .vars.password }}")
	var callerLogs bytes.Buffer
	streams := iostreams.New(nil, nil, io.Discard).WithLogger(slog.New(slog.NewJSONHandler(&callerLogs, nil)), nil)
	config := newDeployTestConfig(1)
	config.Variables = bundleinternal.Variables{"password": canary}
	err := NewZarfDeployer(streams, nil).DeployPackage(t.Context(), &spec.Package{Name: "app", Source: pkgDir, ValuesFiles: []string{valuesPath}}, DeployPackageOptions{
		Config:    config,
		BundleDir: t.TempDir(),
		ClusterDeployFn: func(ctx context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
			assert.Equal(t, canary, opts.Values["password"])
			assert.Equal(t, canary, opts.SetVariables["PASSWORD"])
			zarflogger.From(ctx).Error("backend diagnostic", "password", transformedCanary)
			return fmt.Errorf("backend failure: %s", transformedCanary)
		},
	})

	require.ErrorIs(t, err, ErrDeployPackage)
	require.ErrorContains(t, err, "backend failure: "+transformedCanary)
	assert.NotContains(t, callerLogs.String(), transformedCanary)
	assert.NotContains(t, callerLogs.String(), "backend diagnostic")
}

func TestPrepareValuesAndVariablesSanitizesFileErrors(t *testing.T) {
	tests := []struct {
		name      string
		contents  string
		canary    string
		variables bundleinternal.Variables
		wantError error
	}{
		{name: "template parse", contents: "password: {{ valuesFileCanary }}", canary: "valuesFileCanary", wantError: ErrParseValuesTemplate},
		{
			name:      "template execute",
			contents:  "password: {{ call .vars.password }}",
			canary:    "execution-canary",
			variables: bundleinternal.Variables{"password": func() (string, error) { return "", errors.New("execution-canary") }},
			wantError: ErrRenderValues,
		},
		{name: "YAML parse", contents: "password: {{ .vars.password }}\n  invalid: [", canary: "yaml-file-canary", wantError: ErrParseValues},
	}
	for _, tt := range tests {
		for _, sensitive := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/sensitive=%t", tt.name, sensitive), func(t *testing.T) {
				tmpDir := t.TempDir()
				valuesPath := writeTempYAML(t, tt.contents)
				pkg := &spec.Package{Name: "app", ValuesFiles: []string{valuesPath}}
				variables := tt.variables
				if variables == nil {
					variables = bundleinternal.Variables{"password": tt.canary}
				}
				opts := DeployPackageOptions{Config: &UDSBundleConfig{
					Options:   &bundleinternal.ConfigOptions{TmpDir: tmpDir},
					Variables: variables,
				}}
				if sensitive {
					opts.Config.SensitiveVariables = map[string]bool{"password": true}
				}

				_, _, err := NewZarfDeployer(iostreams.IOStreams{}, nil).prepareValuesAndVariables(t.Context(), iostreams.IOStreams{}, pkg, opts)
				require.ErrorIs(t, err, tt.wantError)
				assert.Contains(t, err.Error(), `package "app"`)
				if !errors.Is(tt.wantError, ErrParseValues) {
					assert.Contains(t, err.Error(), filepath.Base(valuesPath))
				}
				assertRedactedErrorTree(t, err, tt.canary)
				entries, readErr := os.ReadDir(tmpDir)
				require.NoError(t, readErr)
				assert.Empty(t, entries)
			})
		}
	}
}

func TestPrepareValuesAndVariablesCleansUpOnCancellation(t *testing.T) {
	tmpDir := t.TempDir()
	valuesPath := writeTempYAML(t, "value: valid")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	opts := DeployPackageOptions{Config: &UDSBundleConfig{
		Options:   &bundleinternal.ConfigOptions{TmpDir: tmpDir},
		Variables: bundleinternal.Variables{"value": "valid"},
	}}

	_, _, err := NewZarfDeployer(iostreams.IOStreams{}, nil).prepareValuesAndVariables(ctx, iostreams.IOStreams{}, &spec.Package{Name: "app", ValuesFiles: []string{valuesPath}}, opts)
	require.ErrorIs(t, err, ErrParseValues)
	require.ErrorIs(t, err, context.Canceled)
	entries, readErr := os.ReadDir(tmpDir)
	require.NoError(t, readErr)
	assert.Empty(t, entries)
}

func TestDeployPackageLeavesMutationPolicyUnsetForInit(t *testing.T) {
	pkgDir := t.TempDir()
	writeMinimalZarfPackage(t, pkgDir, "init")

	zarfYAMLPath := filepath.Join(pkgDir, layout.ZarfYAML)
	zarfYAML, err := os.ReadFile(zarfYAMLPath)
	require.NoError(t, err)
	//nolint:gosec // G703 treats the test-owned fixture path beneath t.TempDir as attacker-controlled.
	require.NoError(t, os.WriteFile(zarfYAMLPath, []byte(strings.Replace(string(zarfYAML), "ZarfPackageConfig", "ZarfInitConfig", 1)), 0o600))

	for _, tt := range []struct {
		name string
		init *bundleinternal.ZarfInitOptions
	}{
		{name: "omitted block"},
		{name: "omitted policy", init: &bundleinternal.ZarfInitOptions{RegistryPort: 31999}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newDeployTestConfig(1)
			cfg.Options.ZarfInit = tt.init
			called := false
			err := NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{Name: "init", Source: pkgDir}, DeployPackageOptions{
				Config:    cfg,
				BundleDir: t.TempDir(),
				ClusterDeployFn: func(_ context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
					called = true
					assert.Empty(t, opts.AgentMutationPolicy)
					return nil
				},
			})
			require.NoError(t, err)
			assert.True(t, called)
		})
	}
}

func TestDeployPackageSetsConfiguredMutationPolicyForInit(t *testing.T) {
	pkgDir := t.TempDir()
	writeMinimalZarfPackage(t, pkgDir, "init")

	zarfYAMLPath := filepath.Join(pkgDir, layout.ZarfYAML)
	zarfYAML, err := os.ReadFile(zarfYAMLPath)
	require.NoError(t, err)
	//nolint:gosec // G703 treats the test-owned fixture path beneath t.TempDir as attacker-controlled.
	require.NoError(t, os.WriteFile(zarfYAMLPath, []byte(strings.Replace(string(zarfYAML), "ZarfPackageConfig", "ZarfInitConfig", 1)), 0o600))

	config := newDeployTestConfig(1)
	config.Options.ZarfInit = &bundleinternal.ZarfInitOptions{AgentMutationPolicy: "labeled"}
	called := false
	err = NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{Name: "init", Source: pkgDir}, DeployPackageOptions{
		Config:    config,
		BundleDir: t.TempDir(),
		ClusterDeployFn: func(_ context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
			called = true
			assert.Equal(t, state.MutationPolicyLabeled, opts.AgentMutationPolicy)
			return nil
		},
	})

	require.NoError(t, err)
	assert.True(t, called)
}

func TestDeployPackageUsesArchitectureOverrideFromHookConfig(t *testing.T) {
	pkgDir := t.TempDir()
	writeMinimalZarfPackage(t, pkgDir, "app")

	called := false
	err := NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{Name: "app", Source: pkgDir}, DeployPackageOptions{
		Config:    newDeployTestConfig(1),
		BundleDir: t.TempDir(),
		PackageDeployHooks: PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *layout.PackageLayout, _ *packager.DeployOptions, opts *DeployPackageOptions) error {
			opts.Config.Options.SkipArchitectureCheck = true
			return nil
		}},
		ClusterDeployFn: func(_ context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
			called = true
			assert.True(t, opts.SkipArchitectureCheck)
			return nil
		},
	})

	require.NoError(t, err)
	assert.True(t, called)
}

func TestDeployBundleRejectsNilConfigAfterPreDeployHook(t *testing.T) {
	d := NewZarfDeployer(iostreams.IOStreams{}, nil)
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "test"},
		Packages: []spec.Package{{Name: "alpha", Source: "oci://example/alpha:v1"}},
	}

	_, err := d.DeployBundle(t.Context(), b, DeployOptions{
		Config: newDeployTestConfig(1),
		BundleDeployHooks: BundleDeployHooks{
			PreDeploy: func(_ context.Context, _ *spec.UDSBundle, opts *DeployOptions) error {
				opts.Config = nil
				return nil
			},
		},
	})

	require.ErrorContains(t, err, "bundle pre-deploy hook left config invalid")
}

func TestDeployBundleRebindsLoggerAfterPreDeployHook(t *testing.T) {
	streams, _, _, errOut := iostreams.NewTestIOStreams()
	d := NewZarfDeployer(streams, nil)
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "test"},
		Packages: []spec.Package{{Name: "alpha", Source: "oci://example/alpha:v1"}},
	}

	_, err := d.DeployBundle(t.Context(), b, DeployOptions{
		Config: newDeployTestConfig(1),
		BundleDeployHooks: BundleDeployHooks{
			PreDeploy: func(_ context.Context, _ *spec.UDSBundle, opts *DeployOptions) error {
				opts.Config.Options.LogLevel = "error"
				return nil
			},
		},
		PackageDeployFn: func(context.Context, *spec.Package, DeployPackageOptions) error { return nil },
	})

	require.NoError(t, err)
	assert.NotContains(t, errOut.String(), "deploying bundle")
}

func TestDeployPackagePreservesContextErrors(t *testing.T) {
	const canary = "backend-secret-canary"
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{name: "success"},
		{name: "ordinary", cause: errors.New("backend failure")},
		{name: "architecture", cause: errors.New("this package architecture is amd64, but the target cluster only has the arm64 architecture(s)")},
		{name: "pending", cause: errors.New("another operation (install/upgrade/rollback) is in progress")},
		{name: "canceled", cause: context.Canceled},
		{name: "deadline", cause: context.DeadlineExceeded},
		{name: "both", cause: errors.Join(context.Canceled, context.DeadlineExceeded)},
	} {
		for _, sensitive := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/sensitive=%t", tc.name, sensitive), func(t *testing.T) {
				pkgDir := t.TempDir()
				writeMinimalZarfPackage(t, pkgDir, "app")
				cfg := newDeployTestConfig(1)
				cfg.Variables = bundleinternal.Variables{"password": canary}
				cfg.SensitiveVariables = map[string]bool{"password": sensitive}
				var backendErr error
				if tc.cause != nil {
					backendErr = fmt.Errorf("%s: %w", canary, tc.cause)
				}
				err := NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), &spec.Package{Name: "app", Source: pkgDir}, DeployPackageOptions{
					Config:    cfg,
					BundleDir: t.TempDir(),
					ClusterDeployFn: func(context.Context, *layout.PackageLayout, *packager.DeployOptions, bool) error {
						return backendErr
					},
				})
				if backendErr == nil {
					require.NoError(t, err)
					return
				}
				require.ErrorIs(t, err, ErrDeployPackage)
				for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
					assert.Equal(t, errors.Is(backendErr, cause), errors.Is(err, cause))
				}
				want := canary
				if sensitive {
					want = "***"
					assertRedactedErrorTree(t, err, canary)
				}
				require.EqualError(t, err, `package "app": deploying package: `+want+": "+tc.cause.Error())
				assert.NotErrorIs(t, err, backendErr)
			})
		}
	}
}

func assertRedactedErrorTree(t *testing.T, err error, canary string) {
	t.Helper()
	if err == nil {
		return
	}
	assert.NotContains(t, err.Error(), canary)
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range joined.Unwrap() {
			assertRedactedErrorTree(t, cause, canary)
		}
	} else {
		assertRedactedErrorTree(t, errors.Unwrap(err), canary)
	}
}

func TestTemplatePreservesContextErrors(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			const canary = "template-secret-canary"
			valuesPath := writeTempYAML(t, "value: {{ call .vars.value }}")
			vars := bundleinternal.Variables{"value": func() (string, error) {
				return "", fmt.Errorf("%s: %w", canary, cause)
			}}
			_, err := templateValuesFiles(t.Context(), []string{valuesPath}, vars, t.TempDir())
			require.ErrorIs(t, err, ErrRenderValues)
			require.ErrorIs(t, err, cause)
			assertRedactedErrorTree(t, err, canary)
		})
	}
}

func TestParseValuesPreservesDeadline(t *testing.T) {
	valuesPath := writeTempYAML(t, "value: valid")
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	opts := DeployPackageOptions{Config: newDeployTestConfig(1)}
	_, _, err := NewZarfDeployer(iostreams.IOStreams{}, nil).prepareValuesAndVariables(ctx, iostreams.IOStreams{}, &spec.Package{Name: "app", ValuesFiles: []string{valuesPath}}, opts)
	require.ErrorIs(t, err, ErrParseValues)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

//go:build library

package bundle_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/defenseunicorns/uds-cli/pkg/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/bundle/spec"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeployValidatesMergedVariables(t *testing.T) {
	ctx := t.Context()
	schema := []byte(`{"type":"object","required":["replicas"],"properties":{"replicas":{"type":"integer","minimum":1}}}`)
	invalid := bundle.Variables{"replicas": 0}
	require.ErrorIs(t, bundle.ValidateAgainstValuesSchema(ctx, schema, invalid), bundle.ErrInvalidConfig)

	defaults := filepath.Join(t.TempDir(), "defaults.uds.hcl")
	require.NoError(t, os.WriteFile(defaults, []byte(`variables = { replicas = 2 }`), 0o600))
	source := &bundle.DeploySource{
		DefaultsPath: defaults,
		ValuesSchema: schema,
		Bundle: &spec.UDSBundle{
			UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
			Metadata: spec.Metadata{Name: "schema-test"},
			Packages: []spec.Package{{Name: "app", Source: "unused.tar.zst"}},
		},
	}
	stop := errors.New("stopped before package deployment")
	opts := bundle.DeployOptions{
		Config: libraryFixtureConfig(t),
		BundleDeployHooks: bundle.BundleDeployHooks{PreDeploy: func(context.Context, *spec.UDSBundle, *bundle.DeployOptions) error {
			return stop
		}},
	}

	_, err := bundle.Deploy(ctx, source, opts)
	require.ErrorIs(t, err, stop)

	opts.Config.Variables = invalid
	_, err = bundle.Deploy(ctx, source, opts)
	require.ErrorIs(t, err, bundle.ErrDeployBundle)
	require.ErrorIs(t, err, bundle.ErrInvalidConfig)
	require.NotErrorIs(t, err, stop)
}

func TestDeployUsesDeclaredValuesSchema(t *testing.T) {
	const schema = `{"type":"object","required":["replicas"],"properties":{"replicas":{"type":"integer","minimum":1}}}`
	stop := errors.New("stopped before package deployment")

	for _, tt := range []struct {
		name           string
		schemaRef      string
		variables      bundle.Variables
		schemaMissing  bool
		skipValidation bool
		wantErr        error
	}{
		{name: "valid variables", schemaRef: "values.schema.json", variables: bundle.Variables{"replicas": 2}, wantErr: stop},
		{name: "invalid variables", schemaRef: "values.schema.json", variables: bundle.Variables{"replicas": 0}, wantErr: bundle.ErrInvalidConfig},
		{name: "invalid variables validation skipped", schemaRef: "values.schema.json", variables: bundle.Variables{"replicas": 0}, skipValidation: true, wantErr: stop},
		{name: "schema must be adjacent", schemaRef: "schemas/values.schema.json", variables: bundle.Variables{"replicas": 2}, wantErr: spec.ErrInvalidValuesSchemaPath},
		{name: "schema file is missing", schemaRef: "values.schema.json", variables: bundle.Variables{"replicas": 2}, schemaMissing: true, wantErr: bundle.ErrDeployBundle},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			bundlePath := filepath.Join(dir, "bundle.uds.hcl")
			definition := []byte(`
uds { bundle_api_version = "uds.dev/v1alpha1" }
metadata {
  name = "schema-test"
  values { schema = "` + tt.schemaRef + `" }
}
package "app" { source = "unused.tar.zst" }
`)
			require.NoError(t, os.WriteFile(bundlePath, definition, 0o600))
			if !tt.schemaMissing {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "values.schema.json"), []byte(schema), 0o600))
			}

			config := libraryFixtureConfig(t)
			config.Variables = tt.variables
			_, err := bundle.Deploy(t.Context(), &bundle.DeploySource{BundlePath: bundlePath}, bundle.DeployOptions{
				Config:               config,
				SkipValuesValidation: tt.skipValidation,
				BundleDeployHooks: bundle.BundleDeployHooks{PreDeploy: func(context.Context, *spec.UDSBundle, *bundle.DeployOptions) error {
					return stop
				}},
			})
			require.ErrorIs(t, err, bundle.ErrDeployBundle)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestCreatedArtifactUsesDeclaredValuesSchema(t *testing.T) {
	root := t.TempDir()
	packageSource := createLibraryPackage(t, root, "app")
	bundlePath := filepath.Join(root, libraryBundleFileName)
	require.NoError(t, os.WriteFile(bundlePath, []byte(fmt.Sprintf(`
uds { bundle_api_version = "uds.dev/v1alpha1" }
metadata {
  name = "artifact-schema-test"
  version = "1.0.0"
  values { schema = "values.schema.json" }
}
package "app" {
  source = %q
  signature_verification { verify = false }
}
`, packageSource)), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "values.schema.json"), []byte(`{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "type": "object",
  "required": ["replicas"],
  "properties": {"replicas": {"type": "integer"}}
}`), 0o600))

	config := libraryFixtureConfig(t)
	created, err := bundle.Create(t.Context(), bundlePath, bundle.CreateOptions{
		Config:  config,
		Signing: bundle.SigningOptions{Mode: bundle.SigningModeUnsigned},
	})
	require.NoError(t, err)

	source, err := bundle.PrepareDeploySource(t.Context(), iostreams.IOStreams{}, created.OutputPath, t.TempDir(), config.Options.Architecture)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, source.Close()) })

	config.Variables = bundle.Variables{"replicas": "two"}
	stop := errors.New("stopped before package deployment")
	_, err = bundle.Deploy(t.Context(), source, bundle.DeployOptions{
		Config: config,
		BundleDeployHooks: bundle.BundleDeployHooks{PreDeploy: func(context.Context, *spec.UDSBundle, *bundle.DeployOptions) error {
			return stop
		}},
	})
	require.ErrorIs(t, err, bundle.ErrDeployBundle)
	require.ErrorIs(t, err, bundle.ErrInvalidConfig)
	require.NotErrorIs(t, err, stop)
}

func TestCreateRejectsInvalidDeclaredValuesSchema(t *testing.T) {
	for _, tt := range []struct {
		name              string
		schema            string
		wantInvalidConfig bool
	}{
		{name: "missing schema"},
		{name: "malformed schema", schema: `{`, wantInvalidConfig: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			packageSource := createLibraryPackage(t, root, "app")
			bundlePath := filepath.Join(root, libraryBundleFileName)
			require.NoError(t, os.WriteFile(bundlePath, []byte(fmt.Sprintf(`
uds { bundle_api_version = "uds.dev/v1alpha1" }
metadata {
  name = "artifact-schema-test"
  values { schema = "values.schema.json" }
}
package "app" {
  source = %q
  signature_verification { verify = false }
}
`, packageSource)), 0o600))
			if tt.schema != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, "values.schema.json"), []byte(tt.schema), 0o600))
			}

			result, err := bundle.Create(t.Context(), bundlePath, bundle.CreateOptions{
				Config:  libraryFixtureConfig(t),
				Signing: bundle.SigningOptions{Mode: bundle.SigningModeUnsigned},
			})
			require.Nil(t, result)
			require.ErrorIs(t, err, bundle.ErrCreateBundle)
			if tt.wantInvalidConfig {
				require.ErrorIs(t, err, bundle.ErrInvalidConfig)
			}
		})
	}
}

func TestValidateBundleValuesSchema(t *testing.T) {
	schema := []byte(`{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"type": "object",
		"required": ["replicas"],
		"properties": {
			"replicas": {"type": "integer", "minimum": 1, "maximum": 5},
			"log_level": {"enum": ["info", "debug"]},
			"tolerations": {
				"type": "array",
				"items": {"type": "object", "properties": {"key": {"type": "string"}}}
			}
		}
	}`)

	for _, tt := range []struct {
		name      string
		variables bundle.Variables
		wantError string
	}{
		{name: "minimum and omitted optional values", variables: bundle.Variables{"replicas": 1}},
		{name: "maximum and nested object", variables: bundle.Variables{
			"replicas": 5, "log_level": "debug",
			"tolerations": []any{map[string]any{"key": "dedicated", "operator": "Exists"}},
		}},
		{name: "required value missing", variables: bundle.Variables{}, wantError: "replicas is required"},
		{name: "below minimum", variables: bundle.Variables{"replicas": 0}, wantError: "replicas"},
		{name: "above maximum", variables: bundle.Variables{"replicas": 6}, wantError: "replicas"},
		{name: "string instead of integer", variables: bundle.Variables{"replicas": "3"}, wantError: "replicas"},
		{name: "unknown enum value", variables: bundle.Variables{"replicas": 3, "log_level": "trace"}, wantError: "log_level"},
		{name: "invalid nested key", variables: bundle.Variables{
			"replicas": 3, "tolerations": []any{map[string]any{"key": true}},
		}, wantError: "tolerations.0.key"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := bundle.ValidateAgainstValuesSchema(t.Context(), schema, tt.variables)
			if tt.wantError == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, bundle.ErrInvalidConfig)
			require.ErrorContains(t, err, tt.wantError)
		})
	}
}

func TestConfigurationReachesPublicPackageHooks(t *testing.T) {
	source := preparedLibrarySource(t)
	source.DefaultsPath = ""
	config := libraryFixtureConfig(t)
	config.Options.LogLevel = "debug"
	config.Options.PlainHTTP = true
	config.Options.SkipTLSVerify = true
	config.Options.ZarfInit = &bundle.ZarfInitOptions{
		RegistryMode:         "external",
		RegistryURL:          "registry.example.com",
		RegistryPushUsername: "registry-user",
		RegistryPushPassword: "registry-password",
	}
	config.Variables = bundle.Variables{
		"domain": "example.test", "enabled": true, "replicas": 2,
		"nested": bundle.Variables{"name": "api"},
		"map":    map[string]any{"port": 8080},
		"list":   []any{"first", bundle.Variables{"name": "second"}, map[string]any{"name": "third"}},
	}
	stop := errors.New("configuration captured")
	var observed *bundle.UDSBundleConfig
	var bundleDir string
	_, err := bundle.Deploy(t.Context(), source, bundle.DeployOptions{
		Config: config,
		PackageDeployHooks: bundle.PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *bundle.ZarfPackageLayout, opts *bundle.DeployPackageOptions) error {
			observed, bundleDir = opts.Config, opts.BundleDir
			return stop
		}},
	})
	require.ErrorIs(t, err, stop)
	require.NotNil(t, observed)
	assert.Equal(t, config.Options, observed.Options)
	require.NotSame(t, config.Options.ZarfInit, observed.Options.ZarfInit)
	want, err := json.Marshal(config.Variables)
	require.NoError(t, err)
	got, err := json.Marshal(observed.Variables)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
	assert.Equal(t, filepath.Dir(source.BundlePath), bundleDir)
}

func TestDeployRejectsInvalidZarfInitBeforePackageHooks(t *testing.T) {
	source := preparedLibrarySource(t)
	config := libraryFixtureConfig(t)
	config.Options.ZarfInit = &bundle.ZarfInitOptions{RegistryMode: "invalid"}
	called := false

	_, err := bundle.Deploy(t.Context(), source, bundle.DeployOptions{
		Config: config,
		PackageDeployHooks: bundle.PackageDeployHooks{PreDeploy: func(context.Context, *spec.Package, *bundle.ZarfPackageLayout, *bundle.DeployPackageOptions) error {
			called = true
			return nil
		}},
	})

	require.ErrorIs(t, err, bundle.ErrInvalidConfig)
	assert.False(t, called)
}

func TestPackagePreDeployCannotChangeBundleWideZarfInit(t *testing.T) {
	source := preparedLibrarySource(t)
	config := libraryFixtureConfig(t)
	config.Options.ZarfInit = &bundle.ZarfInitOptions{AgentMutationPolicy: "all"}

	_, err := bundle.Deploy(t.Context(), source, bundle.DeployOptions{
		Config: config,
		BundleDeployHooks: bundle.BundleDeployHooks{PreDeploy: func(_ context.Context, _ *spec.UDSBundle, opts *bundle.DeployOptions) error {
			opts.Config.Options.ZarfInit.AgentMutationPolicy = "labeled"
			return nil
		}},
		PackageDeployHooks: bundle.PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *bundle.ZarfPackageLayout, opts *bundle.DeployPackageOptions) error {
			assert.Equal(t, "labeled", opts.Config.Options.ZarfInit.AgentMutationPolicy)
			opts.Config.Options.ZarfInit.AgentMutationPolicy = "all"
			return nil
		}},
	})

	require.ErrorIs(t, err, bundle.ErrPackageHookChangedZarfInit)
	require.ErrorIs(t, err, bundle.ErrInvalidConfig)
	require.ErrorContains(t, err, "use BundleDeployHooks.PreDeploy")
	assert.Equal(t, "all", config.Options.ZarfInit.AgentMutationPolicy)
}

func TestDefaultsMergePreservesCallerConfiguration(t *testing.T) {
	source := preparedLibrarySource(t)
	source.DefaultsPath = filepath.Join(t.TempDir(), "defaults.uds.hcl")
	require.NoError(t, os.WriteFile(source.DefaultsPath, []byte(`variables = {
  domain = sensitive("default.test")
  nested = { keep = "default", override = "default" }
  names = ["default"]
}
`), 0o600))
	config := libraryFixtureConfig(t)
	config.Variables = bundle.Variables{
		"domain": "caller.test",
		"nested": map[string]any{"override": "caller"},
		"names":  []any{"caller"},
	}
	config.SensitiveVariables = map[string]bool{"caller_secret": true}
	before, err := json.Marshal(config.Variables)
	require.NoError(t, err)
	var observed bundle.UDSBundleConfig
	stop := errors.New("merged defaults captured")
	_, err = bundle.Deploy(t.Context(), source, bundle.DeployOptions{
		Config: config,
		PackageDeployHooks: bundle.PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *bundle.ZarfPackageLayout, opts *bundle.DeployPackageOptions) error {
			observed = *opts.Config
			return stop
		}},
	})
	require.ErrorIs(t, err, stop)
	got, err := json.Marshal(observed.Variables)
	require.NoError(t, err)
	assert.JSONEq(t, `{"domain":"caller.test","nested":{"keep":"default","override":"caller"},"names":["caller"]}`, string(got))
	after, err := json.Marshal(config.Variables)
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after))
	assert.Equal(t, map[string]bool{"domain": true, "caller_secret": true}, observed.SensitiveVariables)
}

func TestGlobalCompatibilityOptionsPreserveOperationBehavior(t *testing.T) {
	artifact := createLibraryArtifact(t)
	config := libraryFixtureConfig(t)
	before, err := bundle.Inspect(t.Context(), bundle.InspectOptions{Source: artifact, Config: config})
	require.NoError(t, err)
	config.Global = &bundle.GlobalOptions{LogLevel: "debug", Prompt: true}
	after, err := bundle.Inspect(t.Context(), bundle.InspectOptions{Source: artifact, Config: config})
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestPublicOptionsValidateConfiguration(t *testing.T) {
	checks := []struct {
		name     string
		validate func(*bundle.UDSBundleConfig) error
	}{
		{"create", func(c *bundle.UDSBundleConfig) error {
			return (bundle.CreateOptions{Config: c, Signing: bundle.SigningOptions{Mode: bundle.SigningModeUnsigned}}).Validate()
		}},
		{"deploy", func(c *bundle.UDSBundleConfig) error { return (bundle.DeployOptions{Config: c}).Validate() }},
		{"package deploy", func(c *bundle.UDSBundleConfig) error {
			return (bundle.DeployPackageOptions{Config: c, BundleDir: "."}).Validate()
		}},
		{"remove", func(c *bundle.UDSBundleConfig) error { return (bundle.RemoveOptions{Config: c}).Validate() }},
		{"pull", func(c *bundle.UDSBundleConfig) error { return (bundle.PullOptions{Config: c}).Validate() }},
		{"push", func(c *bundle.UDSBundleConfig) error { return (bundle.PushOptions{Config: c}).Validate() }},
		{"inspect", func(c *bundle.UDSBundleConfig) error {
			return (bundle.InspectOptions{Config: c, Source: "bundle.tar.zst"}).Validate()
		}},
		{"reconfigure", func(c *bundle.UDSBundleConfig) error {
			return (bundle.ReconfigureOptions{Config: c, Suffix: "-configured", Signing: bundle.SigningOptions{Mode: bundle.SigningModeUnsigned}}).Validate()
		}},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			require.NoError(t, check.validate(libraryFixtureConfig(t)))
			require.ErrorIs(t, check.validate(nil), bundle.ErrInvalidConfig)
			require.ErrorIs(t, check.validate(&bundle.UDSBundleConfig{}), bundle.ErrInvalidConfig)
			invalid := libraryFixtureConfig(t)
			invalid.Options.Concurrency = 0
			require.ErrorIs(t, check.validate(invalid), bundle.ErrInvalidConfig)
		})
	}
	require.ErrorIs(t, (bundle.DeployPackageOptions{Config: libraryFixtureConfig(t)}).Validate(), bundle.ErrBundleDirRequired)

	invalidInit := libraryFixtureConfig(t)
	invalidInit.Options.ZarfInit = &bundle.ZarfInitOptions{RegistryMode: "invalid"}
	require.ErrorIs(t, (bundle.DeployOptions{Config: invalidInit}).Validate(), bundle.ErrInvalidConfig)
	require.ErrorIs(t, (bundle.PullOptions{Config: invalidInit}).Validate(), bundle.ErrInvalidConfig)
	require.ErrorIs(t, (bundle.RemoveOptions{Config: invalidInit}).Validate(), bundle.ErrInvalidConfig)
}

func TestDeployTemplatesPublicVariables(t *testing.T) {
	for _, missing := range []bool{false, true} {
		name := "nested maps and lists"
		if missing {
			name = "missing variable"
		}
		t.Run(name, func(t *testing.T) {
			source := preparedLibrarySource(t)
			values := filepath.Join(t.TempDir(), "values.yaml")
			require.NoError(t, os.WriteFile(values, []byte(`replicas: {{ .vars.replicas }}
name: {{ .vars.nested.name }}
items:
{{ range .vars.items }}  - {{ . }}
{{ end }}`), 0o600))
			source.Bundle.Packages[1].ValuesFiles = []string{values}
			config := libraryFixtureConfig(t)
			config.Variables = bundle.Variables{
				"replicas": 2,
				"nested":   map[string]any{"name": "consumer"},
				"items":    []any{"first", "second"},
			}
			if missing {
				delete(config.Variables, "nested")
			}
			stop := errors.New("valid values reached package hook")
			called := false
			_, err := bundle.Deploy(t.Context(), source, bundle.DeployOptions{
				Config: config, Packages: []string{"app"}, Force: true,
				PackageDeployHooks: bundle.PackageDeployHooks{PreDeploy: func(context.Context, *spec.Package, *bundle.ZarfPackageLayout, *bundle.DeployPackageOptions) error {
					called = true
					return stop
				}},
			})
			require.ErrorIs(t, err, bundle.ErrDeployBundle)
			if missing {
				require.NotErrorIs(t, err, stop)
				require.ErrorContains(t, err, `rendering values file "values.yaml"`)
				assert.NotContains(t, err.Error(), "map has no entry for key")
				assert.False(t, called)
			} else {
				require.ErrorIs(t, err, stop)
				assert.True(t, called)
			}
			entries, err := os.ReadDir(config.Options.TmpDir)
			require.NoError(t, err)
			assert.Empty(t, entries)
			assert.FileExists(t, values)
		})
	}
}

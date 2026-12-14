// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaults(t *testing.T) {
	r := NewConfigResolver()
	opts := r.Defaults()

	require.Equal(t, "info", opts.LogLevel)
	require.Equal(t, runtime.GOARCH, opts.Architecture)
	require.False(t, opts.PlainHTTP)
	require.False(t, opts.SkipTLSVerify)
	require.Equal(t, 10, opts.Concurrency)
	require.Equal(t, os.TempDir(), opts.TmpDir)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, ".uds-cache"), opts.CacheDir)
}

func TestResolveCacheDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tt := range []struct {
		name    string
		hcl     string
		flag    string
		changed bool
		want    string
	}{
		{name: "default", want: filepath.Join(home, ".uds-cache")},
		{name: "HCL", hcl: "configured", want: "configured"},
		{name: "empty HCL retains default", want: filepath.Join(home, ".uds-cache")},
		{name: "explicit flag", hcl: "configured", flag: "override", changed: true, want: "override"},
		{name: "empty flag retains HCL", hcl: "configured", changed: true, want: "configured"},
		{name: "empty flag retains default", changed: true, want: filepath.Join(home, ".uds-cache")},
		{name: "HCL tilde", hcl: "~/configured", want: filepath.Join(home, "configured")},
		{name: "flag tilde", hcl: "configured", flag: "~/override", changed: true, want: filepath.Join(home, "override")},
		{name: "home", flag: "~", changed: true, want: home},
		{name: "literal tilde", flag: "cache/~literal", changed: true, want: "cache/~literal"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var configPath string
			if tt.name != "default" {
				configPath = filepath.Join(t.TempDir(), "config.uds.hcl")
				require.NoError(t, os.WriteFile(configPath, fmt.Appendf(nil, "options { uds_cache = %q }", tt.hcl), 0o600))
			}
			cmd := &cobra.Command{}
			registerTestFlags(cmd)
			cmd.Flags().String("config", configPath, "config path")
			if tt.changed {
				require.NoError(t, cmd.Flags().Set("uds-cache", tt.flag))
			}
			flags := SnapshotFlags(cmd)
			assert.Equal(t, tt.changed, flags.CacheDirChanged)
			resolved, _, err := NewConfigResolver().Resolve(t.Context(), iostreams.IOStreams{}, flags, "")
			require.NoError(t, err)
			assert.Equal(t, tt.want, resolved.Options.CacheDir)
			assert.Equal(t, tt.want, toInternalConfig(resolved).Options.CacheDir)
			assert.NoDirExists(t, filepath.Join(home, ".uds-cache"))
		})
	}
}

func TestResolveCacheWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	if _, err := os.UserHomeDir(); err == nil {
		t.Skip("platform can determine home without HOME")
	}
	r := NewConfigResolver()
	assert.Equal(t, ".uds-cache", r.Defaults().CacheDir)
	path := t.TempDir()
	for _, tt := range []struct {
		name    string
		hcl     string
		flag    string
		changed bool
		want    string
	}{
		{name: "default", want: ".uds-cache"},
		{name: "empty flag retains default", changed: true, want: ".uds-cache"},
		{name: "HCL", hcl: "configured", want: "configured"},
		{name: "empty flag retains HCL", hcl: "configured", changed: true, want: "configured"},
		{name: "explicit flag", hcl: "configured", flag: path, changed: true, want: path},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			registerTestFlags(cmd)
			cmd.Flags().String("config", "", "config path")
			if tt.hcl != "" {
				configPath := filepath.Join(t.TempDir(), "config.uds.hcl")
				require.NoError(t, os.WriteFile(configPath, fmt.Appendf(nil, "options { uds_cache = %q }", tt.hcl), 0o600))
				require.NoError(t, cmd.Flags().Set("config", configPath))
			}
			if tt.changed {
				require.NoError(t, cmd.Flags().Set("uds-cache", tt.flag))
			}
			resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
			require.NoError(t, err)
			assert.Equal(t, tt.want, resolved.Options.CacheDir)
			assert.Equal(t, tt.want, toInternalConfig(resolved).Options.CacheDir)
		})
	}
	_, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, CLIFlags{CacheDir: "~/configured", CacheDirChanged: true}, "")
	require.ErrorContains(t, err, "expanding cache directory")
}

func TestApplySetVariables(t *testing.T) {
	config := &bundle.UDSBundleConfig{Variables: bundle.Variables{
		"domain":   "from-config.example",
		"existing": true,
	}, SensitiveVariables: map[string]bool{"existing": true}}

	err := applySetVariables(t.Context(), config, []string{`domain=sensitive("from-cli.example")`, "replicas=3"})
	require.NoError(t, err)
	assert.Equal(t, bundle.Variables{
		"domain":   "from-cli.example",
		"existing": true,
		"replicas": float64(3),
	}, config.Variables)
	assert.Equal(t, map[string]bool{"existing": true, "domain": true}, config.SensitiveVariables)
}

func TestApplySetVariables_NoEntriesPreservesNilVariables(t *testing.T) {
	config := &bundle.UDSBundleConfig{}

	err := applySetVariables(t.Context(), config, nil)

	require.NoError(t, err)
	assert.Nil(t, config.Variables)
}

func TestApplySetVariablesDoesNotLeakConversionDetails(t *testing.T) {
	config := &bundle.UDSBundleConfig{}
	err := applySetVariables(t.Context(), config, []string{`credential={"secret-canary"=null}`})
	require.ErrorIs(t, err, bundleinternal.ErrInvalidVariables)
	require.ErrorContains(t, err, `parsing --set variable "credential"`)
	require.ErrorContains(t, err, "converting --set value: invalid variables")
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		assert.NotContains(t, cause.Error(), "secret-canary")
	}
}

func TestMergeHCL_NilPointer(t *testing.T) {
	r := NewConfigResolver()
	base := bundle.ConfigOptions{
		LogLevel:     "info",
		Architecture: "amd64",
		TmpDir:       "/tmp",
		Concurrency:  10,
	}
	result := r.MergeHCL(base, nil)
	assert.Equal(t, base, result, "nil hcl should return base unchanged")
}

func TestMergeHCL(t *testing.T) {
	r := NewConfigResolver()

	tests := []struct {
		name     string
		base     bundle.ConfigOptions
		hcl      *bundle.ConfigOptions
		expected bundle.ConfigOptions
	}{
		{
			name: "nil-like HCL (all zero values) preserves base",
			base: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				TmpDir:       "/tmp",
				Concurrency:  10,
			},
			hcl: &bundle.ConfigOptions{},
			expected: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				TmpDir:       "/tmp",
				Concurrency:  10,
			},
		},
		{
			name: "HCL overrides architecture",
			base: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				TmpDir:       "/tmp",
				Concurrency:  10,
			},
			hcl: &bundle.ConfigOptions{
				Architecture: "arm64",
			},
			expected: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "arm64",
				TmpDir:       "/tmp",
				Concurrency:  10,
			},
		},
		{
			name: "HCL overrides concurrency only",
			base: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				TmpDir:       "/tmp",
				Concurrency:  10,
			},
			hcl: &bundle.ConfigOptions{
				Concurrency: 5,
			},
			expected: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				TmpDir:       "/tmp",
				Concurrency:  5,
			},
		},
		{
			name: "HCL sets PlainHTTP true",
			base: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				Concurrency:  10,
			},
			hcl: &bundle.ConfigOptions{
				PlainHTTP: true,
			},
			expected: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				Concurrency:  10,
				PlainHTTP:    true,
			},
		},
		{
			name: "HCL sets all fields",
			base: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				TmpDir:       "/tmp",
				Concurrency:  10,
			},
			hcl: &bundle.ConfigOptions{
				LogLevel:      "debug",
				Architecture:  "arm64",
				PlainHTTP:     true,
				SkipTLSVerify: true,
				TmpDir:        "/custom-tmp",
				Concurrency:   20,
			},
			expected: bundle.ConfigOptions{
				LogLevel:      "debug",
				Architecture:  "arm64",
				PlainHTTP:     true,
				SkipTLSVerify: true,
				TmpDir:        "/custom-tmp",
				Concurrency:   20,
			},
		},
		{
			name: "HCL bool false is indistinguishable from unset (preserves base)",
			base: bundle.ConfigOptions{
				PlainHTTP: false,
			},
			hcl: &bundle.ConfigOptions{
				PlainHTTP: false, // looks same as unset
			},
			expected: bundle.ConfigOptions{
				PlainHTTP: false,
			},
		},
		{
			name: "HCL replaces zarf init options",
			base: bundle.ConfigOptions{
				ZarfInit: &bundle.ZarfInitOptions{RegistryMode: "nodeport"},
			},
			hcl: &bundle.ConfigOptions{
				ZarfInit: &bundle.ZarfInitOptions{RegistryMode: "external", RegistryURL: "registry.example.com"},
			},
			expected: bundle.ConfigOptions{
				ZarfInit: &bundle.ZarfInitOptions{RegistryMode: "external", RegistryURL: "registry.example.com"},
			},
		},
		{
			name: "HCL overrides log_level",
			base: bundle.ConfigOptions{
				LogLevel:     "info",
				Architecture: "amd64",
				Concurrency:  10,
			},
			hcl: &bundle.ConfigOptions{
				LogLevel: "debug",
			},
			expected: bundle.ConfigOptions{
				LogLevel:     "debug",
				Architecture: "amd64",
				Concurrency:  10,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := r.MergeHCL(tt.base, tt.hcl)
			assert.Equal(t, tt.expected, result)
			if tt.hcl != nil && tt.hcl.ZarfInit != nil {
				require.NotSame(t, tt.hcl.ZarfInit, result.ZarfInit)
			}
		})
	}
}

// registerTestFlags mirrors the persistent flags from NewBundleCommand and root command.
func registerTestFlags(cmd *cobra.Command) {
	r := NewConfigResolver()
	defaults := r.Defaults()
	cmd.Flags().StringP("log-level", "l", "info", "log level")
	cmd.Flags().Bool("prompt", false, "enable interactive confirmation prompts")
	cmd.Flags().StringP("architecture", "a", defaults.Architecture, "target architecture")
	cmd.Flags().Bool("skip-architecture-check", defaults.SkipArchitectureCheck, "skip architecture check")
	cmd.Flags().Bool("plain-http", defaults.PlainHTTP, "use plain HTTP")
	cmd.Flags().Bool("skip-tls-verify", defaults.SkipTLSVerify, "skip TLS verification")
	cmd.Flags().String("uds-cache", defaults.CacheDir, "cache directory")
	cmd.Flags().String("tmp-dir", defaults.TmpDir, "temp directory")
	cmd.Flags().Int("concurrency", defaults.Concurrency, "concurrency")
}

func TestSkipArchitectureCheckResolution(t *testing.T) {
	r := NewConfigResolver()

	tests := []struct {
		name       string
		hcl        *bundle.ConfigOptions
		cliValue   string
		want       bool
		wantChange bool
	}{
		{name: "nothing configured defaults to false"},
		{name: "HCL enables architecture override", hcl: &bundle.ConfigOptions{SkipArchitectureCheck: true}, want: true},
		{name: "explicit CLI false overrides HCL true", hcl: &bundle.ConfigOptions{SkipArchitectureCheck: true}, cliValue: "false", wantChange: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			registerTestFlags(cmd)
			if tt.wantChange {
				require.NoError(t, cmd.Flags().Set("skip-architecture-check", tt.cliValue))
			}

			resolved := r.MergeHCL(r.Defaults(), tt.hcl)
			resolved = r.OverlayCLI(SnapshotFlags(cmd), resolved)

			assert.Equal(t, tt.want, resolved.SkipArchitectureCheck)
		})
	}
}

func TestOverlayCLI_NoFlagsChanged(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)

	base := bundle.ConfigOptions{
		LogLevel:     "debug",
		Architecture: "arm64",
		Concurrency:  5,
		TmpDir:       "/custom",
	}

	result := r.OverlayCLI(SnapshotFlags(cmd), base)
	assert.Equal(t, base, result, "no flags changed; base should be returned unchanged")
}

func TestOverlayCLI_AllFlagsChanged(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)

	require.NoError(t, cmd.Flags().Set("log-level", "error"))
	require.NoError(t, cmd.Flags().Set("architecture", "s390x"))
	require.NoError(t, cmd.Flags().Set("plain-http", "true"))
	require.NoError(t, cmd.Flags().Set("skip-tls-verify", "true"))
	require.NoError(t, cmd.Flags().Set("tmp-dir", "/cli-tmp"))
	require.NoError(t, cmd.Flags().Set("concurrency", "42"))

	base := bundle.ConfigOptions{
		LogLevel:     "info",
		Architecture: "arm64",
		Concurrency:  5,
		TmpDir:       "/hcl-tmp",
	}

	result := r.OverlayCLI(SnapshotFlags(cmd), base)

	assert.Equal(t, "error", result.LogLevel)
	assert.Equal(t, "s390x", result.Architecture)
	assert.True(t, result.PlainHTTP)
	assert.True(t, result.SkipTLSVerify)
	assert.Equal(t, "/cli-tmp", result.TmpDir)
	assert.Equal(t, 42, result.Concurrency)
}

func TestOverlayCLI_PartialFlags(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)

	require.NoError(t, cmd.Flags().Set("architecture", "arm64"))

	base := bundle.ConfigOptions{
		LogLevel:     "info",
		Architecture: "amd64",
		Concurrency:  5,
		TmpDir:       "/hcl-tmp",
		PlainHTTP:    true,
	}

	result := r.OverlayCLI(SnapshotFlags(cmd), base)

	assert.Equal(t, "info", result.LogLevel, "unchanged flag should preserve base")
	assert.Equal(t, "arm64", result.Architecture, "CLI flag should override")
	assert.Equal(t, 5, result.Concurrency, "unchanged flag should preserve base")
	assert.Equal(t, "/hcl-tmp", result.TmpDir, "unchanged flag should preserve base")
	assert.True(t, result.PlainHTTP, "unchanged flag should preserve base")
}

func TestOverlayCLI_CLIOverridesHCL(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)

	require.NoError(t, cmd.Flags().Set("architecture", "s390x"))

	// Simulate HCL having set architecture to arm64
	base := bundle.ConfigOptions{
		Architecture: "arm64",
		Concurrency:  10,
	}

	result := r.OverlayCLI(SnapshotFlags(cmd), base)
	assert.Equal(t, "s390x", result.Architecture, "CLI should override HCL")
}

func TestOverlayCLI_CLISetsZeroishValue(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)

	require.NoError(t, cmd.Flags().Set("concurrency", "1"))

	base := bundle.ConfigOptions{
		Architecture: runtime.GOARCH,
		Concurrency:  5,
	}

	result := r.OverlayCLI(SnapshotFlags(cmd), base)
	assert.Equal(t, 1, result.Concurrency, "CLI should set concurrency to 1")
}

func TestOverlayCLI_LogLevelChanged(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)

	require.NoError(t, cmd.Flags().Set("log-level", "debug"))

	base := bundle.ConfigOptions{
		LogLevel:     "info",
		Architecture: runtime.GOARCH,
		Concurrency:  10,
	}

	result := r.OverlayCLI(SnapshotFlags(cmd), base)
	assert.Equal(t, "debug", result.LogLevel, "CLI --log-level should override base")
}

func TestMultiLayerPrecedence(t *testing.T) {
	r := NewConfigResolver()
	builtinLogLevel := "info"
	builtinArch := runtime.GOARCH
	builtinConcurrency := 10
	builtinPlainHTTP := false

	tests := []struct {
		name            string
		configFileOpts  *bundle.ConfigOptions // config.uds.hcl options, nil means no specified
		cliFlags        map[string]string     // layer 4: CLI flags
		defaultFileVars bundle.Variables      // defaults.uds.hcl (variables only), nil means no file
		configFileVars  bundle.Variables      // config.uds.hcl variables, nil means not specified
		wantLogLevel    string
		wantArch        string
		wantConc        int
		wantPlainHTTP   bool
		wantVars        bundle.Variables
	}{
		// -- Option Overrides
		{
			name:            "no defaults file, no config file, no CLI options uses built-in default options and no variables",
			configFileOpts:  nil,
			cliFlags:        nil,
			defaultFileVars: nil,
			configFileVars:  nil,
			wantLogLevel:    builtinLogLevel,
			wantArch:        builtinArch,
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        nil,
		},
		{
			name:            "config file options overrides built-in default options",
			configFileOpts:  &bundle.ConfigOptions{LogLevel: "debug", Architecture: "ia64", Concurrency: 1, PlainHTTP: true},
			cliFlags:        nil,
			defaultFileVars: nil,
			configFileVars:  nil,
			wantLogLevel:    "debug",
			wantArch:        "ia64",
			wantConc:        1,
			wantPlainHTTP:   true,
			wantVars:        nil,
		},
		{
			name:            "config file options partial overrides built-in default options",
			configFileOpts:  &bundle.ConfigOptions{LogLevel: "debug", Concurrency: 1},
			cliFlags:        nil,
			defaultFileVars: nil,
			configFileVars:  nil,
			wantLogLevel:    "debug",
			wantArch:        builtinArch,
			wantConc:        1,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        nil,
		},
		{
			name:            "CLI options overrides built-in default options",
			configFileOpts:  nil,
			cliFlags:        map[string]string{"log-level": "warning", "architecture": "s390x", "concurrency": "2", "plain-http": "true"},
			defaultFileVars: nil,
			configFileVars:  nil,
			wantLogLevel:    "warning",
			wantArch:        "s390x",
			wantConc:        2,
			wantPlainHTTP:   true,
			wantVars:        nil,
		},
		{
			name:            "CLI options partial overrides built-in default options",
			configFileOpts:  nil,
			cliFlags:        map[string]string{"log-level": "warning", "architecture": "s390x"},
			defaultFileVars: nil,
			configFileVars:  nil,
			wantLogLevel:    "warning",
			wantArch:        "s390x",
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        nil,
		},
		{
			name:            "CLI options overrides config file options",
			configFileOpts:  &bundle.ConfigOptions{LogLevel: "debug", Architecture: "ia64", Concurrency: 1, PlainHTTP: true},
			cliFlags:        map[string]string{"log-level": "warning", "architecture": "s390x", "concurrency": "2", "plain-http": "false"},
			defaultFileVars: nil,
			configFileVars:  nil,
			wantLogLevel:    "warning",
			wantArch:        "s390x",
			wantConc:        2,
			wantPlainHTTP:   false,
			wantVars:        nil,
		},
		{
			name:            "CLI options partial overrides config file options",
			configFileOpts:  &bundle.ConfigOptions{LogLevel: "debug", Architecture: "ia64", Concurrency: 1, PlainHTTP: true},
			cliFlags:        map[string]string{"architecture": "s390x", "concurrency": "2"},
			defaultFileVars: nil,
			configFileVars:  nil,
			wantLogLevel:    "debug",
			wantArch:        "s390x",
			wantConc:        2,
			wantPlainHTTP:   true,
			wantVars:        nil,
		},
		// -- Variable overrides
		{
			name:            "defaults file vars applied with no config file vars",
			configFileOpts:  nil,
			cliFlags:        nil,
			defaultFileVars: bundle.Variables{"a": "a-default-value", "b": bundle.Variables{"c": true, "d": "d-default-value"}},
			configFileVars:  nil,
			wantLogLevel:    builtinLogLevel,
			wantArch:        builtinArch,
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        bundle.Variables{"a": "a-default-value", "b": bundle.Variables{"c": true, "d": "d-default-value"}},
		},
		{
			name:            "config file vars applied with no default file vars",
			configFileOpts:  nil,
			cliFlags:        nil,
			defaultFileVars: nil,
			configFileVars:  bundle.Variables{"a": "a-config-value", "b": bundle.Variables{"c": false, "d": "d-config-value"}},
			wantLogLevel:    builtinLogLevel,
			wantArch:        builtinArch,
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        bundle.Variables{"a": "a-config-value", "b": bundle.Variables{"c": false, "d": "d-config-value"}},
		},
		{
			name:            "config file variables overrides default file variables",
			configFileOpts:  nil,
			cliFlags:        nil,
			defaultFileVars: bundle.Variables{"a": "a-default-value", "b": bundle.Variables{"c": true, "d": "d-default-value"}},
			configFileVars:  bundle.Variables{"a": "a-config-value", "b": bundle.Variables{"c": false, "d": "d-config-value"}},
			wantLogLevel:    builtinLogLevel,
			wantArch:        builtinArch,
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        bundle.Variables{"a": "a-config-value", "b": bundle.Variables{"c": false, "d": "d-config-value"}},
		},
		{
			name:            "config file vars partial override defaults file vars",
			configFileOpts:  nil,
			cliFlags:        nil,
			defaultFileVars: bundle.Variables{"a": "a-default-value", "b": bundle.Variables{"c": true, "d": "d-default-value"}},
			configFileVars:  bundle.Variables{"a": "a-config-value"},
			wantLogLevel:    builtinLogLevel,
			wantArch:        builtinArch,
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        bundle.Variables{"a": "a-config-value", "b": bundle.Variables{"c": true, "d": "d-default-value"}},
		},
		{
			name:            "config file vars partial override nested map defaults file vars",
			configFileOpts:  nil,
			cliFlags:        nil,
			defaultFileVars: bundle.Variables{"a": "a-default-value", "b": bundle.Variables{"c": true, "d": "d-default-value"}},
			configFileVars:  bundle.Variables{"b": bundle.Variables{"d": "d-config-value"}},
			wantLogLevel:    builtinLogLevel,
			wantArch:        builtinArch,
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        bundle.Variables{"a": "a-default-value", "b": bundle.Variables{"c": true, "d": "d-config-value"}},
		},
		{
			name:            "default and config file vars merged if no conflict",
			configFileOpts:  nil,
			cliFlags:        nil,
			defaultFileVars: bundle.Variables{"a": "a-default-value", "b": bundle.Variables{"c": true, "d": "d-default-value"}},
			configFileVars:  bundle.Variables{"e": "e-config-value", "f": bundle.Variables{"g": false, "h": "h-config-value"}},
			wantLogLevel:    builtinLogLevel,
			wantArch:        builtinArch,
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars: bundle.Variables{
				"a": "a-default-value",
				"b": bundle.Variables{"c": true, "d": "d-default-value"},
				"e": "e-config-value",
				"f": bundle.Variables{"g": false, "h": "h-config-value"},
			},
		},
		// -- Config file has both options and variables
		{
			name:            "config file options and variables are applied independently",
			configFileOpts:  &bundle.ConfigOptions{LogLevel: "debug", Architecture: "ia64"},
			cliFlags:        nil,
			defaultFileVars: bundle.Variables{"a": "a-default-value"},
			configFileVars:  bundle.Variables{"a": "a-config-value", "b": "b-config-value"},
			wantLogLevel:    "debug",
			wantArch:        "ia64",
			wantConc:        builtinConcurrency,
			wantPlainHTTP:   builtinPlainHTTP,
			wantVars:        bundle.Variables{"a": "a-config-value", "b": "b-config-value"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Layer 1: Go defaults
			base := r.Defaults()

			// Layer 2: defaults.uds.hcl variables (options not supported)
			vars := mergeVariables(nil, tt.defaultFileVars)

			// Layer 3: config.uds.hcl options and variables
			if tt.configFileOpts != nil {
				base = r.MergeHCL(base, tt.configFileOpts)
			}
			vars = mergeVariables(vars, tt.configFileVars)

			// Layer 4: CLI flags (options only; variables are not settable via CLI)
			cmd := &cobra.Command{}
			registerTestFlags(cmd)
			for k, v := range tt.cliFlags {
				require.NoError(t, cmd.Flags().Set(k, v))
			}
			result := r.OverlayCLI(SnapshotFlags(cmd), base)

			assert.Equal(t, tt.wantLogLevel, result.LogLevel)
			assert.Equal(t, tt.wantArch, result.Architecture)
			assert.Equal(t, tt.wantConc, result.Concurrency)
			assert.Equal(t, tt.wantPlainHTTP, result.PlainHTTP)
			assert.Equal(t, tt.wantVars, vars)
		})
	}
}

func TestResolve_DefaultsOnly(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	resolved, configPath, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.NoError(t, err)

	assert.Equal(t, "info", resolved.Options.LogLevel)
	assert.Equal(t, runtime.GOARCH, resolved.Options.Architecture)
	assert.Equal(t, os.TempDir(), resolved.Options.TmpDir)
	assert.Equal(t, 10, resolved.Options.Concurrency)
	assert.False(t, resolved.Options.PlainHTTP)
	assert.Nil(t, resolved.Variables)
	assert.Empty(t, configPath)
}

func TestResolve_WithHCLConfig(t *testing.T) {
	r := NewConfigResolver()
	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(configPath, []byte(`
options {
  architecture = "arm64"
  concurrency  = 5
}

variables = {
  cluster_name = "test-cluster"
}
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")
	require.NoError(t, cmd.Flags().Set("config", configPath))

	resolved, resolvedConfigPath, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.NoError(t, err)

	assert.Equal(t, "info", resolved.Options.LogLevel)
	assert.Equal(t, "arm64", resolved.Options.Architecture)
	assert.Equal(t, 5, resolved.Options.Concurrency)
	assert.Equal(t, os.TempDir(), resolved.Options.TmpDir, "unset HCL fields should preserve defaults")
	assert.Equal(t, configPath, resolvedConfigPath)
	assert.Equal(t, "test-cluster", resolved.Variables["cluster_name"])
}

func TestResolveBaseAndApplyBundleDefaults(t *testing.T) {
	r := NewConfigResolver()
	bundleDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, bundleDefaultsFileName), []byte(`
variables = {
  from_defaults = "default"
  overridden    = sensitive("default")
  from_defaults_sensitive = sensitive("default-secret")
}
`), 0o600))
	configPath := filepath.Join(t.TempDir(), "config.uds.hcl")
	require.NoError(t, os.WriteFile(configPath, []byte(`
options {
  architecture = sensitive("arm64")
}
variables = {
  overridden  = "config"
  from_config = "config"
  from_config_sensitive = sensitive("config-secret")
}
signature_verification {
  public_key = "trusted-public-key"
}
`), 0o600))

	flags := CLIFlags{
		ConfigPath:         configPath,
		PlainHTTP:          true,
		PlainHTTPChanged:   true,
		Concurrency:        3,
		ConcurrencyChanged: true,
		TmpDir:             bundleDir,
		TmpDirChanged:      true,
		Prompt:             true,
	}
	base, gotConfigPath, err := r.resolveBase(t.Context(), iostreams.IOStreams{}, flags)
	require.NoError(t, err)
	assert.Equal(t, configPath, gotConfigPath)
	assert.Equal(t, "arm64", base.Options.Architecture)
	assert.True(t, base.Options.PlainHTTP)
	assert.Equal(t, 3, base.Options.Concurrency)
	assert.Equal(t, bundleDir, base.Options.TmpDir)
	assert.Equal(t, bundle.Variables{"overridden": "config", "from_config": "config", "from_config_sensitive": "config-secret"}, base.Variables)
	assert.Equal(t, map[string]bool{"from_config_sensitive": true}, base.SensitiveVariables)
	require.NotNil(t, base.SignatureVerification)
	assert.Equal(t, "trusted-public-key", base.SignatureVerification.PublicKey)

	resolved, err := r.applyBundleDefaults(t.Context(), iostreams.IOStreams{}, base, bundleDir)
	require.NoError(t, err)
	assert.Equal(t, "default", resolved.Variables["from_defaults"])
	assert.Equal(t, "config", resolved.Variables["overridden"])
	assert.Equal(t, "config", resolved.Variables["from_config"])
	assert.Equal(t, map[string]bool{"overridden": true, "from_defaults_sensitive": true, "from_config_sensitive": true}, resolved.SensitiveVariables)
	assert.Equal(t, base.Options, resolved.Options)
	assert.NotSame(t, base.Options, resolved.Options)
	resolved.Options.Concurrency = 99
	resolved.Options.LogLevel = "debug"
	assert.Equal(t, 3, base.Options.Concurrency)
	assert.Equal(t, "info", base.Options.LogLevel)
	assert.Equal(t, bundle.Variables{"overridden": "config", "from_config": "config", "from_config_sensitive": "config-secret"}, base.Variables, "base config must not be mutated")
}

func TestResolve_CLIOverridesHCL(t *testing.T) {
	r := NewConfigResolver()
	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(configPath, []byte(`
locals { target = "arm64" }
options {
  architecture = local.target
  concurrency  = 5
}
variables = { target = local.target }
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")
	require.NoError(t, cmd.Flags().Set("config", configPath))
	require.NoError(t, cmd.Flags().Set("architecture", "s390x"))

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.NoError(t, err)

	assert.Equal(t, "s390x", resolved.Options.Architecture, "CLI should override HCL")
	assert.Equal(t, 5, resolved.Options.Concurrency, "non-overridden HCL value should persist")
	assert.Equal(t, "arm64", resolved.Variables["target"], "locals should remain file-defined")
}

func TestResolve_InvalidConfigPath(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")
	require.NoError(t, cmd.Flags().Set("config", "/nonexistent/config.uds.hcl"))

	_, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.ErrorContains(t, err, "failed to parse config")
}

func TestResolve_NoConfigFlag(t *testing.T) {
	r := NewConfigResolver()
	// When --config flag doesn't exist on the command (e.g. not registered),
	// GetString returns "" and we skip HCL parsing.
	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	// Deliberately not registering --config flag

	resolved, configPath, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.NoError(t, err)

	assert.Equal(t, "info", resolved.Options.LogLevel)
	assert.Equal(t, runtime.GOARCH, resolved.Options.Architecture)
	assert.Empty(t, configPath)
	assert.Nil(t, resolved.Variables)
}

func TestResolve_LogLevelCLIOverride(t *testing.T) {
	r := NewConfigResolver()
	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")
	require.NoError(t, cmd.Flags().Set("log-level", "debug"))

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.NoError(t, err)

	assert.Equal(t, "debug", resolved.Options.LogLevel, "CLI --log-level should override default")
}

func TestResolve_HCLLogLevelOverride(t *testing.T) {
	r := NewConfigResolver()
	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(configPath, []byte(`
options {
  log_level = "warn"
}
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")
	require.NoError(t, cmd.Flags().Set("config", configPath))

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.NoError(t, err)

	assert.Equal(t, "warn", resolved.Options.LogLevel, "HCL log_level should override default")
}

func TestResolve_CLILogLevelOverridesHCL(t *testing.T) {
	r := NewConfigResolver()
	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(configPath, []byte(`
options {
  log_level = "warn"
}
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")
	require.NoError(t, cmd.Flags().Set("config", configPath))
	require.NoError(t, cmd.Flags().Set("log-level", "error"))

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.NoError(t, err)

	assert.Equal(t, "error", resolved.Options.LogLevel, "CLI --log-level should override HCL log_level")
}

func TestResolve_InvalidHCLLogLevel(t *testing.T) {
	r := NewConfigResolver()
	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(configPath, []byte(`
options {
  log_level = "invalid-level"
}
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")
	require.NoError(t, cmd.Flags().Set("config", configPath))

	_, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "")
	require.ErrorContains(t, err, "invalid log level")
}

// --- defaults.uds.hcl tests ---

func TestResolve_DefaultsFile_VariablesApplied(t *testing.T) {
	r := NewConfigResolver()
	bundleDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, bundleDefaultsFileName), []byte(`
variables = {
  domain = "default.dev"
  feature = {
    auth = true
  }
}
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), bundleDir)
	require.NoError(t, err)

	assert.Equal(t, "default.dev", resolved.Variables["domain"])
	feature, ok := resolved.Variables["feature"].(bundle.Variables)
	require.True(t, ok)
	assert.Equal(t, true, feature["auth"])
}

func TestResolve_NoDefaultsFile_Skipped(t *testing.T) {
	r := NewConfigResolver()
	bundleDir := t.TempDir() // no defaults.uds.hcl

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), bundleDir)
	require.NoError(t, err)

	assert.Equal(t, runtime.GOARCH, resolved.Options.Architecture, "should use Go defaults when no defaults file")
	assert.Nil(t, resolved.Variables)
}

func TestResolve_InvalidBundleDir_Skipped(t *testing.T) {
	r := NewConfigResolver()

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), "/nonexistent/path")
	require.NoError(t, err, "invalid bundleDir should be skipped; ValidateBundlePath catches this later")
	assert.Equal(t, runtime.GOARCH, resolved.Options.Architecture)
}

func TestResolve_DefaultsFile_OptionsBlockNotAllowed(t *testing.T) {
	r := NewConfigResolver()
	bundleDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, bundleDefaultsFileName), []byte(`
options {
  architecture = "amd64"
}
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	_, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), bundleDir)
	require.ErrorIs(t, err, bundleinternal.ErrInvalidDefaults)
	assert.Contains(t, err.Error(), bundleDefaultsFileName)
}

func TestResolve_DefaultsFile_InvalidHCL(t *testing.T) {
	r := NewConfigResolver()
	bundleDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, bundleDefaultsFileName), []byte(`
this is not valid HCL {{{
`), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	_, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), bundleDir)
	require.ErrorContains(t, err, bundleDefaultsFileName)
}

func TestResolve_DefaultsFile_BundleDirIsFilePath(t *testing.T) {
	r := NewConfigResolver()
	bundleDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, bundleDefaultsFileName), []byte(`
variables = {
  a = "a-default-value"
}
`), 0o600))
	// Simulate passing a file path (e.g. /path/to/bundle.uds.hcl) instead of directory
	bundleFilePath := filepath.Join(bundleDir, bundleFileName)
	require.NoError(t, os.WriteFile(bundleFilePath, []byte(""), 0o600))

	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	resolved, _, err := r.Resolve(t.Context(), iostreams.IOStreams{}, SnapshotFlags(cmd), bundleFilePath)
	require.NoError(t, err)

	assert.Equal(t, "a-default-value", resolved.Variables["a"], "should find defaults.uds.hcl in parent dir of file path")
}

// --- SnapshotFlags tests ---

func TestSnapshotFlags_NoFlagsChanged(t *testing.T) {
	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	f := SnapshotFlags(cmd)

	assert.False(t, f.LogLevelChanged)
	assert.False(t, f.ArchitectureChanged)
	assert.False(t, f.PlainHTTPChanged)
	assert.False(t, f.SkipTLSVerifyChanged)
	assert.False(t, f.TmpDirChanged)
	assert.False(t, f.ConcurrencyChanged)
	assert.Empty(t, f.ConfigPath)
}

func TestSnapshotFlags_AllFlagsChanged(t *testing.T) {
	cmd := &cobra.Command{}
	registerTestFlags(cmd)
	cmd.Flags().String("config", "", "config path")

	require.NoError(t, cmd.Flags().Set("log-level", "debug"))
	require.NoError(t, cmd.Flags().Set("architecture", "arm64"))
	require.NoError(t, cmd.Flags().Set("plain-http", "true"))
	require.NoError(t, cmd.Flags().Set("skip-tls-verify", "true"))
	require.NoError(t, cmd.Flags().Set("tmp-dir", "/custom"))
	require.NoError(t, cmd.Flags().Set("concurrency", "5"))
	require.NoError(t, cmd.Flags().Set("prompt", "true"))
	require.NoError(t, cmd.Flags().Set("config", "/some/config.uds.hcl"))

	f := SnapshotFlags(cmd)

	assert.True(t, f.LogLevelChanged)
	assert.Equal(t, "debug", f.LogLevel)
	assert.True(t, f.ArchitectureChanged)
	assert.Equal(t, "arm64", f.Architecture)
	assert.True(t, f.PlainHTTPChanged)
	assert.True(t, f.PlainHTTP)
	assert.True(t, f.SkipTLSVerifyChanged)
	assert.True(t, f.SkipTLSVerify)
	assert.True(t, f.TmpDirChanged)
	assert.Equal(t, "/custom", f.TmpDir)
	assert.True(t, f.ConcurrencyChanged)
	assert.Equal(t, 5, f.Concurrency)
	assert.True(t, f.Prompt)
	assert.Equal(t, "/some/config.uds.hcl", f.ConfigPath)
}

func TestSnapshotFlags_MissingFlagsNoPanic(t *testing.T) {
	// SnapshotFlags on a command that has none of the expected flags must not panic.
	cmd := &cobra.Command{}
	// No flags registered at all

	require.NotPanics(t, func() {
		f := SnapshotFlags(cmd)
		// All Changed bits must be false; values are zero
		assert.False(t, f.LogLevelChanged)
		assert.False(t, f.ConcurrencyChanged)
	})
}

func TestCommandMasksSensitiveLogLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.uds.hcl")
	require.NoError(t, os.WriteFile(path, []byte(`options { log_level = sensitive("private-level") }`), 0o600))
	streams, _, _, diagnostics := iostreams.NewTestIOStreams()
	cmd := NewBundleCommand(streams)
	cmd.SetArgs([]string{"create", "--unsigned", "--config", path})
	err := cmd.ExecuteContext(t.Context())
	require.ErrorContains(t, err, "invalid log level")
	assert.NotContains(t, err.Error(), "private-level")
	assert.NotContains(t, diagnostics.String(), "private-level")
}

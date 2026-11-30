// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/logger"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/defenseunicorns/uds-cli/pkg/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/spf13/cobra"
)

// CLIFlags holds a snapshot of CLI flag values together with their Changed() bits.
// It exists so config resolution does not depend on *cobra.Command, keeping
// command execution independent of Cobra.
type CLIFlags struct {
	ConfigPath                   string // --config (always read; empty when unset)
	LogLevel                     string
	LogLevelChanged              bool
	Architecture                 string
	ArchitectureChanged          bool
	SkipArchitectureCheck        bool
	SkipArchitectureCheckChanged bool
	PlainHTTP                    bool
	PlainHTTPChanged             bool
	SkipTLSVerify                bool
	SkipTLSVerifyChanged         bool
	CacheDir                     string
	CacheDirChanged              bool
	TmpDir                       string
	TmpDirChanged                bool
	Concurrency                  int
	ConcurrencyChanged           bool
	Prompt                       bool
}

// SnapshotFlags reads every CLI flag the resolver needs from cmd, plus its Changed() bit.
func SnapshotFlags(cmd *cobra.Command) CLIFlags {
	var f CLIFlags
	f.ConfigPath, _ = cmd.Flags().GetString("config")
	f.LogLevel, _ = cmd.Flags().GetString("log-level")
	f.LogLevelChanged = cmd.Flags().Changed("log-level")
	f.Architecture, _ = cmd.Flags().GetString("architecture")
	f.ArchitectureChanged = cmd.Flags().Changed("architecture")
	f.SkipArchitectureCheck, _ = cmd.Flags().GetBool("skip-architecture-check")
	f.SkipArchitectureCheckChanged = cmd.Flags().Changed("skip-architecture-check")
	f.PlainHTTP, _ = cmd.Flags().GetBool("plain-http")
	f.PlainHTTPChanged = cmd.Flags().Changed("plain-http")
	f.SkipTLSVerify, _ = cmd.Flags().GetBool("skip-tls-verify")
	f.SkipTLSVerifyChanged = cmd.Flags().Changed("skip-tls-verify")
	f.CacheDir, _ = cmd.Flags().GetString("uds-cache")
	f.CacheDirChanged = cmd.Flags().Changed("uds-cache")
	f.TmpDir, _ = cmd.Flags().GetString("tmp-dir")
	f.TmpDirChanged = cmd.Flags().Changed("tmp-dir")
	f.Concurrency, _ = cmd.Flags().GetInt("concurrency")
	f.ConcurrencyChanged = cmd.Flags().Changed("concurrency")
	f.Prompt, _ = cmd.Flags().GetBool("prompt")
	return f
}

// ConfigResolver encapsulates the four-layer config resolution logic:
// defaults → defaults.uds.hcl → config.uds.hcl → CLI flags.
type ConfigResolver struct{}

// NewConfigResolver returns a new ConfigResolver.
func NewConfigResolver() *ConfigResolver {
	return &ConfigResolver{}
}

// Defaults returns ConfigOptions with sensible defaults per ADR-0006.
func (r *ConfigResolver) Defaults() bundle.ConfigOptions {
	homeDir, _ := os.UserHomeDir()
	return bundle.ConfigOptions{
		LogLevel:     "info",
		Architecture: runtime.GOARCH,
		CacheDir:     filepath.Join(homeDir, bundleinternal.UDSCacheDirName),
		TmpDir:       os.TempDir(),
		Concurrency:  10,
	}
}

// MergeHCL merges HCL-parsed options into a defaults base.
// Only non-zero HCL values overwrite the base. This is necessary because
// gohcl decodes missing fields as Go zero values, so a partial options {}
// block would otherwise erase defaults for unset fields.
//
// Limitation: bool fields cannot distinguish "explicitly set to false" from
// "not set" in HCL. If a user writes `plain_http = false` in config.uds.hcl,
// it looks the same as omitting the field. This is acceptable because false
// is the default for all bool options.
func (r *ConfigResolver) MergeHCL(base bundle.ConfigOptions, hcl *bundle.ConfigOptions) bundle.ConfigOptions {
	if hcl == nil {
		return base
	}
	if hcl.LogLevel != "" {
		base.LogLevel = hcl.LogLevel
	}
	if hcl.Architecture != "" {
		base.Architecture = hcl.Architecture
	}
	if hcl.PlainHTTP {
		base.PlainHTTP = hcl.PlainHTTP
	}
	if hcl.SkipTLSVerify {
		base.SkipTLSVerify = hcl.SkipTLSVerify
	}
	if hcl.CacheDir != "" {
		base.CacheDir = hcl.CacheDir
	}
	if hcl.TmpDir != "" {
		base.TmpDir = hcl.TmpDir
	}
	if hcl.Concurrency != 0 {
		base.Concurrency = hcl.Concurrency
	}
	if hcl.SkipArchitectureCheck {
		base.SkipArchitectureCheck = true
	}
	if hcl.ZarfInit != nil {
		zarfInit := *hcl.ZarfInit
		base.ZarfInit = &zarfInit
	}
	return base
}

// OverlayCLI overlays CLI flag values onto a base ConfigOptions.
// Only flags explicitly set by the user (Changed bits in flags) are applied.
// This ensures config.uds.hcl values are preserved unless the user overrides
// them on the command line.
func (r *ConfigResolver) OverlayCLI(flags CLIFlags, base bundle.ConfigOptions) bundle.ConfigOptions {
	if flags.LogLevelChanged {
		base.LogLevel = flags.LogLevel
	}
	if flags.ArchitectureChanged {
		base.Architecture = flags.Architecture
	}
	if flags.PlainHTTPChanged {
		base.PlainHTTP = flags.PlainHTTP
	}
	if flags.SkipTLSVerifyChanged {
		base.SkipTLSVerify = flags.SkipTLSVerify
	}
	if flags.CacheDirChanged && flags.CacheDir != "" {
		base.CacheDir = flags.CacheDir
	}
	if flags.TmpDirChanged {
		base.TmpDir = flags.TmpDir
	}
	if flags.ConcurrencyChanged {
		base.Concurrency = flags.Concurrency
	}
	if flags.SkipArchitectureCheckChanged {
		base.SkipArchitectureCheck = flags.SkipArchitectureCheck
	}
	return base
}

// Resolve applies defaults, config, and explicit CLI flags in precedence order.
// bundlePath is the user-provided bundle path (directory or file); when non-empty,
// Resolve looks for defaults.uds.hcl in that directory. Pass "" to skip defaults.
// Returns the merged UDSBundleConfig and the config file path (empty if no --config flag).
func (r *ConfigResolver) Resolve(ctx context.Context, streams iostreams.IOStreams, flags CLIFlags, bundlePath string) (*bundle.UDSBundleConfig, string, error) {
	base, configPath, err := r.resolveBase(ctx, streams, flags)
	if err != nil {
		return nil, "", err
	}
	resolved, err := r.applyBundleDefaults(ctx, streams, base, bundlePath)
	if err != nil {
		return nil, "", err
	}
	return resolved, configPath, nil
}

// resolveBase resolves configuration that is available before a bundle source
// has been prepared. Bundle defaults are applied later by applyBundleDefaults.
func (r *ConfigResolver) resolveBase(ctx context.Context, streams iostreams.IOStreams, flags CLIFlags) (*bundle.UDSBundleConfig, string, error) {
	userCfg, err := r.parseUserConfig(ctx, streams, flags)
	if err != nil {
		return nil, "", err
	}

	sensitiveOptions := userCfg.SensitiveOptions
	options := r.OverlayCLI(flags, r.MergeHCL(r.Defaults(), fromInternalOptions(userCfg.Options)))
	scope := redact.FromContext(ctx)
	scope.Add(toInternalOptions(&options).SensitiveValues(sensitiveOptions)...)
	options.CacheDir, err = expandCacheDir(options.CacheDir)
	if err != nil {
		return nil, "", err
	}
	if sensitiveOptions["uds_cache"] {
		scope.Add(options.CacheDir)
	}
	if _, err := logger.ParseLevel(options.LogLevel); err != nil {
		return nil, "", err
	}

	return &bundle.UDSBundleConfig{
		Options:               &options,
		SignatureVerification: fromInternalVerificationPolicy(userCfg.SignatureVerification),
		Variables:             fromInternalVariables(userCfg.Variables),
		SensitiveVariables:    bundleinternal.MergeSensitiveVariables(nil, userCfg.SensitiveVariables),
	}, flags.ConfigPath, nil
}

func expandCacheDir(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expanding cache directory: %w: %w", ErrResolvePath, err)
	}
	if path == "~" {
		return homeDir, nil
	}
	return filepath.Join(homeDir, path[2:]), nil
}

// applyBundleDefaults merges adjacent or materialized bundle defaults beneath
// explicit config variables without mutating the base configuration.
func (r *ConfigResolver) applyBundleDefaults(ctx context.Context, streams iostreams.IOStreams, base *bundle.UDSBundleConfig, bundlePath string) (*bundle.UDSBundleConfig, error) {
	defaults, err := r.loadBundleDefaults(ctx, streams, bundlePath)
	if err != nil {
		return nil, err
	}

	options := *base.Options
	if base.Options.ZarfInit != nil {
		zarfInit := *base.Options.ZarfInit
		options.ZarfInit = &zarfInit
	}
	resolved := &bundle.UDSBundleConfig{Options: &options, SignatureVerification: base.SignatureVerification}
	var variables bundle.Variables
	var marks map[string]bool
	if defaults != nil {
		variables = defaults.Variables
		marks = defaults.SensitiveVariables
	}
	resolved.Variables = mergeVariables(variables, base.Variables)
	resolved.SensitiveVariables = bundleinternal.MergeSensitiveVariables(marks, base.SensitiveVariables)
	if len(resolved.SensitiveVariables) != 0 {
		redact.FromContext(ctx).Add(toInternalVariables(resolved.Variables).SensitiveValues(resolved.SensitiveVariables)...)
	}
	return resolved, nil
}

// parseUserConfig returns an empty configuration when --config is omitted.
func (r *ConfigResolver) parseUserConfig(ctx context.Context, streams iostreams.IOStreams, flags CLIFlags) (*bundleinternal.UDSBundleConfig, error) {
	if flags.ConfigPath == "" {
		return &bundleinternal.UDSBundleConfig{}, nil
	}
	cfg, err := bundleinternal.NewHCLParser("", streams).ParseBundleConfig(ctx, flags.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config: %w: %w", ErrParseConfig, err)
	}
	return cfg, nil
}

func fromInternalVerificationPolicy(policy *bundleinternal.SignatureVerification) *bundle.VerificationPolicy {
	if policy == nil {
		return nil
	}
	result := &bundle.VerificationPolicy{PublicKey: policy.PublicKey}
	if policy.Keyless != nil {
		result.Keyless = &bundle.KeylessVerification{
			CertificateIdentity: policy.Keyless.CertificateIdentity, CertificateIdentityRegexp: policy.Keyless.CertificateIdentityRegexp,
			CertificateOIDCIssuer: policy.Keyless.CertificateOIDCIssuer, CertificateOIDCIssuerRegexp: policy.Keyless.CertificateOIDCIssuerRegexp,
			TrustedRoot: policy.Keyless.TrustedRoot,
		}
	}
	return result
}

// loadBundleDefaults looks for defaults.uds.hcl in the bundle directory and parses it if present.
// Returns nil (not an error) when the file does not exist or bundlePath is not accessible.
func (r *ConfigResolver) loadBundleDefaults(ctx context.Context, streams iostreams.IOStreams, bundlePath string) (*bundle.UDSBundleConfig, error) {
	if bundlePath == "" {
		return nil, nil
	}

	dir := bundlePath
	info, err := os.Stat(bundlePath)
	if err != nil {
		// Log and skip defaults if bundlePath not found/accessible. ValidateBundlePath will report this error
		streams.Debug("bundle path not accessible, skipping defaults", "path", bundlePath, "error", err)
		return nil, nil
	}
	if !info.IsDir() {
		dir = filepath.Dir(bundlePath)
	}

	defaultsPath, err := bundleinternal.AdjacentDefaultsPath(dir)
	if err != nil {
		return nil, fmt.Errorf("%w in %q: %w", ErrAccessDefaults, dir, err)
	}
	if defaultsPath == "" {
		return nil, nil
	}

	streams.Debug("loading bundle defaults", "path", defaultsPath)
	vars, sensitive, err := bundleinternal.ParseDefaults(ctx, defaultsPath)
	if err != nil {
		return nil, err
	}

	return &bundle.UDSBundleConfig{Variables: fromInternalVariables(vars), SensitiveVariables: sensitive}, nil
}

func mergeVariables(base, overrides bundle.Variables) bundle.Variables {
	return fromInternalVariables(bundleinternal.MergeVariables(toInternalVariables(base), toInternalVariables(overrides)))
}

func applySetVariables(ctx context.Context, config *bundle.UDSBundleConfig, entries []string) error {
	if len(entries) == 0 {
		return nil
	}
	variables, marked, err := bundleinternal.ParseSetVariables(ctx, entries)
	if err != nil {
		return err
	}
	merged := bundleinternal.MergeVariables(toInternalVariables(config.Variables), variables)
	config.Variables = fromInternalVariables(merged)
	config.SensitiveVariables = bundleinternal.MergeSensitiveVariables(config.SensitiveVariables, marked)
	redact.FromContext(ctx).Add(merged.SensitiveValues(config.SensitiveVariables)...)
	return nil
}

func toInternalVariables(variables bundle.Variables) bundleinternal.Variables {
	if variables == nil {
		return nil
	}
	converted := make(bundleinternal.Variables, len(variables))
	for key, value := range variables {
		converted[key] = toInternalVariableValue(value)
	}
	return converted
}

func toInternalVariableValue(value any) any {
	switch value := value.(type) {
	case bundle.Variables:
		return toInternalVariables(value)
	case map[string]any:
		return toInternalVariables(bundle.Variables(value))
	case []any:
		converted := make([]any, len(value))
		for i, item := range value {
			converted[i] = toInternalVariableValue(item)
		}
		return converted
	default:
		return value
	}
}

func fromInternalVariables(variables bundleinternal.Variables) bundle.Variables {
	if variables == nil {
		return nil
	}
	converted := make(bundle.Variables, len(variables))
	for key, value := range variables {
		converted[key] = fromInternalVariableValue(value)
	}
	return converted
}

func fromInternalOptions(options *bundleinternal.ConfigOptions) *bundle.ConfigOptions {
	if options == nil {
		return nil
	}
	var zarfInit *bundle.ZarfInitOptions
	if options.ZarfInit != nil {
		converted := bundle.ZarfInitOptions(*options.ZarfInit)
		zarfInit = &converted
	}
	return &bundle.ConfigOptions{
		LogLevel:              options.LogLevel,
		Architecture:          options.Architecture,
		PlainHTTP:             options.PlainHTTP,
		SkipTLSVerify:         options.SkipTLSVerify,
		CacheDir:              options.CacheDir,
		TmpDir:                options.TmpDir,
		Concurrency:           options.Concurrency,
		SkipArchitectureCheck: options.SkipArchitectureCheck,
		ZarfInit:              zarfInit,
	}
}

func toInternalOptions(options *bundle.ConfigOptions) *bundleinternal.ConfigOptions {
	if options == nil {
		return nil
	}
	var zarfInit *bundleinternal.ZarfInitOptions
	if options.ZarfInit != nil {
		converted := bundleinternal.ZarfInitOptions(*options.ZarfInit)
		zarfInit = &converted
	}
	return &bundleinternal.ConfigOptions{
		LogLevel:              options.LogLevel,
		Architecture:          options.Architecture,
		PlainHTTP:             options.PlainHTTP,
		SkipTLSVerify:         options.SkipTLSVerify,
		CacheDir:              options.CacheDir,
		TmpDir:                options.TmpDir,
		Concurrency:           options.Concurrency,
		SkipArchitectureCheck: options.SkipArchitectureCheck,
		ZarfInit:              zarfInit,
	}
}

func fromInternalVariableValue(value any) any {
	switch value := value.(type) {
	case bundleinternal.Variables:
		return fromInternalVariables(value)
	case map[string]any:
		return fromInternalVariables(bundleinternal.Variables(value))
	case []any:
		converted := make([]any, len(value))
		for i, item := range value {
			converted[i] = fromInternalVariableValue(item)
		}
		return converted
	default:
		return value
	}
}

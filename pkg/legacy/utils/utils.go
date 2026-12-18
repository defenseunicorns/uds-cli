// Copyright 2024-2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package utils provides utility fns for UDS-CLI
package utils

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/defenseunicorns/pkg/helpers/v2"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/config"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/message"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/types"
	goyaml "github.com/goccy/go-yaml"
	"github.com/mholt/archives"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/zarf-dev/zarf/src/api"
	zarfoci "github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // Preserve the Legacy ORAS v2 integration.
	"github.com/zarf-dev/zarf/src/pkg/packager"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/zoci" //nolint:staticcheck // Preserve the Legacy ORAS v2 integration.
	"oras.land/oras-go/v2/content"
)

// ReadPackageYAML reads a package definition using Zarf's schema-neutral parser.
func ReadPackageYAML(path string) (api.Package, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return api.Package{}, err
	}
	return ReadPackageYAMLBytes(data)
}

// ReadPackageYAMLBytes parses a package definition using Zarf's schema-neutral parser.
func ReadPackageYAMLBytes(data []byte) (api.Package, error) {
	// Zarf exposes its multi-document parser through the OCI metadata reader.
	desc := content.NewDescriptorFromBytes(layout.ZarfLayerMediaTypeBlob, data)
	desc.Annotations = map[string]string{ocispec.AnnotationTitle: layout.ZarfYAML}
	root := &zarfoci.Manifest{Manifest: ocispec.Manifest{Layers: []ocispec.Descriptor{desc}}}
	fetcher := content.FetcherFunc(func(context.Context, ocispec.Descriptor) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	})
	return zoci.FetchZarfYAML(context.Background(), root, fetcher)
}

// IsValidTarballPath returns true if the path is a valid tarball path to a bundle tarball
func IsValidTarballPath(path string) bool {
	if helpers.InvalidPath(path) || helpers.IsDir(path) {
		return false
	}
	name := filepath.Base(path)
	if name == "" {
		return false
	}
	if !strings.HasPrefix(name, config.BundlePrefix) {
		return false
	}
	re := regexp.MustCompile(`^uds-bundle-.*-.*.tar(.zst)?$`)
	return re.MatchString(name)
}

// IncludeComponent checks if a component has been specified in a a list of components (used for filtering optional components)
func IncludeComponent(componentToCheck string, filteredComponents []api.Component) bool {
	for _, component := range filteredComponents {
		// get component name from annotation
		nameWithSuffix := strings.Split(componentToCheck, "components/")[1]
		componentName := strings.Split(nameWithSuffix, ".tar")[0]
		if componentName == component.Name {
			return true
		}
	}
	return false
}

// ConfigureLogs sets up the log file, log cache and output for the CLI
func ConfigureLogs(cmd *cobra.Command) error {
	// don't configure UDS logs for vendored cmds
	if strings.HasPrefix(cmd.Use, "zarf") || strings.HasPrefix(cmd.Use, "run") {
		return nil
	}

	// create a temporary log file
	ts := time.Now().Format("2006-01-02-15-04-05")
	tmpLogFile, err := os.CreateTemp("", fmt.Sprintf("uds-%s-*.log", ts))
	if err != nil {
		message.WarnErr(err, "Error creating a log file in a temporary directory")
		return err
	}
	tmpLogLocation := tmpLogFile.Name()

	writer, err := message.UseLogFile(tmpLogFile)
	if err != nil {
		return err
	}
	pterm.SetDefaultOutput(io.MultiWriter(os.Stderr, writer))

	// Set up cache dir and cache logs file
	cacheDir := filepath.Join(config.CommonOptions.CachePath)
	if err := os.MkdirAll(cacheDir, 0o0755); err != nil { // Ensure the directory exists
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	// remove old cache logs file, and set up symlink to the new log file
	os.Remove(filepath.Join(config.CommonOptions.CachePath, config.CachedLogs))
	if err = os.Symlink(tmpLogLocation, filepath.Join(config.CommonOptions.CachePath, config.CachedLogs)); err != nil {
		return err
	}

	// don't print the note for inspect cmds because they are used in automation
	if !strings.Contains(cmd.Use, "inspect") {
		message.Notef("Saving log file to %s", tmpLogLocation)
	}
	return nil
}

// ExtractJSON extracts and unmarshals a tarballed JSON file into a type.
// Returns fs.SkipAll once the target file is found so the archive stream
// stops decompressing the remaining entries.
func ExtractJSON(j any, expectedFilepath string) archives.FileHandler {
	return func(_ context.Context, file archives.FileInfo) error {
		if file.NameInArchive != expectedFilepath {
			return nil
		}

		stream, err := file.Open()
		if err != nil {
			return err
		}
		defer stream.Close()

		fileBytes, err := io.ReadAll(stream)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(fileBytes, &j); err != nil {
			return err
		}
		return fs.SkipAll
	}
}

// ExtractBytes returns an archives.FileHandler that extracts a byte contents of a file from an archive.
// Returns fs.SkipAll once the target file is found so the archive stream
// stops decompressing the remaining entries.
func ExtractBytes(b *[]byte, expectedFilepath string) archives.FileHandler {
	return func(_ context.Context, file archives.FileInfo) error {
		if file.NameInArchive != expectedFilepath {
			return nil
		}

		stream, err := file.Open()
		if err != nil {
			return err
		}
		defer stream.Close()

		fileBytes, err := io.ReadAll(stream)
		if err != nil {
			return err
		}

		*b = fileBytes
		return fs.SkipAll
	}
}

// ExtractFile returns an archives.FileHandler that extracts a file from an archive
func ExtractFile(expectedFilepath, outDirPath string) archives.FileHandler {
	return extractFiles(expectedFilepath, outDirPath)
}

// ExtractAllFiles returns a archives.FileHandler that extracts all the contents of the archive into the provided outDirPath
func ExtractAllFiles(outDirPath string) archives.FileHandler {
	return extractFiles("", outDirPath)
}

// extractFiles returns an archives.FileHandler that extracts file(s) from an archive.
// If the provided extractedPath is empty, all files will be extracted.
// When extracting a single targeted file, fs.SkipAll is returned after the file
// is written so the archive stream stops decompressing the remaining entries.
func extractFiles(expectedFilepath string, outDirPath string) archives.FileHandler {
	return func(_ context.Context, file archives.FileInfo) error {
		// If an expectedFilepath was provided and it doesn't match the name of this file; do nothing
		if expectedFilepath != "" && file.NameInArchive != expectedFilepath {
			return nil
		}

		outPath := filepath.Join(outDirPath, file.NameInArchive)

		// If the entry is a directory, just create it and return
		if file.IsDir() {
			return os.MkdirAll(outPath, 0755)
		}

		// For files, ensure parent directory exists
		err := os.MkdirAll(filepath.Dir(outPath), 0755)
		if err != nil {
			return err
		}

		// Create the output file
		outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return err
		}
		defer outFile.Close()

		// Open the stream from the archive
		stream, err := file.Open()
		if err != nil {
			return err
		}
		defer stream.Close()

		// Stream directly from the archive to the file without loading everything into memory
		if _, err := io.Copy(outFile, stream); err != nil {
			return err
		}
		if expectedFilepath != "" {
			return fs.SkipAll
		}
		return nil
	}
}

// ToLocalFile takes an arbitrary type, typically a struct, marshals it into JSON and stores it as a local file
func ToLocalFile(t any, filePath string) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	tFile, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer tFile.Close()
	_, err = tFile.Write(b)
	if err != nil {
		return err
	}
	return nil
}

// IsRemotePkg returns true if the Zarf package is remote
func IsRemotePkg(pkg types.Package) bool {
	return pkg.Repository != ""
}

func hasScheme(s string) bool {
	return strings.Contains(s, "://")
}

// hasDomain checks if a string contains a domain.
// It assumes the domain is at the beginning of a URL and there is no scheme (e.g., oci://).
func hasDomain(s string) bool {
	dotIndex := strings.Index(s, ".")
	firstSlashIndex := strings.Index(s, "/")

	// dot exists; dot is not first char; not preceded by any / if / exists
	return dotIndex != -1 && dotIndex != 0 && (firstSlashIndex == -1 || firstSlashIndex > dotIndex)
}

func hasPort(s string) bool {
	// look for colon and port (e.g localhost:31999)
	colonIndex := strings.Index(s, ":")
	firstSlashIndex := strings.Index(s, "/")
	endIndex := firstSlashIndex
	if firstSlashIndex == -1 {
		endIndex = len(s) - 1
	}
	if colonIndex != -1 {
		port := s[colonIndex+1 : endIndex]

		// port valid number ?
		_, err := strconv.Atoi(port)
		if err == nil {
			return true
		}
	}
	return false
}

// IsRegistryURL checks if a string is a URL
func IsRegistryURL(s string) bool {
	if hasScheme(s) || hasDomain(s) || hasPort(s) {
		return true
	}

	return false
}

// ReadYAMLStrict reads a YAML file into a struct, with strict parsing
func ReadYAMLStrict(path string, destConfig any) error {
	message.Debugf("Reading YAML at %s", path)

	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open file at %s: %v", path, err)
	}
	defer file.Close()

	// First try with strict mode
	fileBytes, err := io.ReadAll(file)
	if err != nil {
		return fmt.Errorf("failed to read file at %s: %v", path, err)
	}

	err = goyaml.UnmarshalWithOptions(fileBytes, destConfig, goyaml.Strict())
	if err != nil {
		message.Warnf("failed strict unmarshalling of YAML at %s: %v", path, err)

		// Try again with non-strict mode
		err = goyaml.UnmarshalWithOptions(fileBytes, destConfig)
		if err != nil {
			return fmt.Errorf("failed to unmarshal YAML at %s: %v", path, err)
		}
	}
	return nil
}

// CheckYAMLSourcePath checks if the provided YAML source path is valid
func CheckYAMLSourcePath(source string) error {
	// check if the source is a YAML file
	isYaml := strings.HasSuffix(source, ".yaml") || strings.HasSuffix(source, ".yml")
	if !isYaml {
		return errors.New("source must have .yaml or yml file extension")
	}
	// Check if the file exists
	if isInvalid := helpers.InvalidPath(source); isInvalid {
		return fmt.Errorf("file %s does not exist or has incorrect permissions", source)
	}

	return nil
}

// JSONValue prints any value as JSON.
func JSONValue(value any) (string, error) {
	bytes, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	return string(bytes), nil
}

// CanWriteToDir verifies the process can write to the provided directory
func CanWriteToDir(dir string) error {
	if dir == "" {
		dir = "."
	}

	if err := os.MkdirAll(dir, 0o0755); err != nil {
		return fmt.Errorf("failed to create directory %q: %w", dir, err)
	}

	file, err := os.CreateTemp(dir, ".permcheck")
	if err != nil {
		return err
	}

	// we don't care much for errors on closing & removing, we only want to validate that we can create
	_ = file.Close()
	_ = os.Remove(file.Name())

	return nil
}

// GetPackageVerificationStrategy determines the package verification strategy in which to pass to the Zarf SDK based on the skipSignatureValidation flag
func GetPackageVerificationStrategy(skipSignatureValidation bool) layout.VerificationStrategy {
	if skipSignatureValidation {
		return layout.VerifyNever
	}
	return layout.VerifyAlways
}

// LoadPackage fetches and loads a Zarf package from the specified source. Signed packages are
// verified unless verification is skipped; supplying verification material also requires a signature.
func LoadPackage(ctx context.Context, source string, opts packager.LoadOptions) (_ *layout.PackageLayout, err error) {
	verificationStrategy := opts.VerificationStrategy

	// Load the package without package verification, in case it is unsigned
	opts.VerificationStrategy = layout.VerifyNever
	pkgLayout, err := packager.LoadPackage(ctx, source, opts)
	if err != nil {
		return pkgLayout, err
	}

	if err := requireSignatureWhenVerificationConfigured(pkgLayout.IsSigned(), verificationStrategy, opts.VerifyBlobOptions); err != nil {
		return nil, err
	}

	// Verify if package is signed and verificationStrategy not set to never (skip)
	if pkgLayout.IsSigned() && verificationStrategy != layout.VerifyNever {
		verifyOpts := resolveVerifyBlobOptions(opts.VerifyBlobOptions)
		err := pkgLayout.VerifyPackageSignature(ctx, verifyOpts)
		if err != nil {
			return nil, err
		}
	}

	return pkgLayout, nil
}

// LoadFromDir loads a package from the given directory path. Signed packages are verified unless
// verification is skipped; supplying verification material also requires a signature.
func LoadPackageFromDir(ctx context.Context, dirPath string, opts layout.PackageLayoutOptions) (*layout.PackageLayout, error) {
	verificationStrategy := opts.VerificationStrategy

	// Load the package without package verification, in case it is unsigned
	opts.VerificationStrategy = layout.VerifyNever
	pkgLayout, err := layout.LoadFromDir(ctx, dirPath, opts)
	if err != nil {
		return pkgLayout, err
	}

	if err := requireSignatureWhenVerificationConfigured(pkgLayout.IsSigned(), verificationStrategy, opts.VerifyBlobOptions); err != nil {
		return nil, err
	}

	// Verify if package is signed and verificationStrategy not set to never (skip)
	if pkgLayout.IsSigned() && verificationStrategy != layout.VerifyNever {
		verifyOpts := resolveVerifyBlobOptions(opts.VerifyBlobOptions)
		err := pkgLayout.VerifyPackageSignature(ctx, verifyOpts)
		if err != nil {
			return nil, err
		}
	}

	return pkgLayout, nil
}

// requireSignatureWhenVerificationConfigured prevents verification configuration from silently
// accepting an unsigned package. An explicit skip-signature-validation request bypasses this check.
func requireSignatureWhenVerificationConfigured(isSigned bool, verificationStrategy layout.VerificationStrategy, verifyOpts *signing.VerifyBlobOptions) error {
	if verificationStrategy != layout.VerifyNever && !isSigned && verifyOpts != nil {
		return errors.New("package is unsigned, but signature verification was configured")
	}
	return nil
}

// VerifyBlobOptionsFromKey constructs VerifyBlobOptions from a public key path.
// Returns nil if keyPath is empty.
func VerifyBlobOptionsFromKey(keyPath string) *signing.VerifyBlobOptions {
	if keyPath == "" {
		return nil
	}
	opts := signing.DefaultVerifyBlobOptions()
	opts.Key = keyPath
	return &opts
}

// ValidateVerifyBlobConfig validates the package signing configuration.
func ValidateVerifyBlobConfig(pkg types.Package) error {
	if pkg.HasPublicKey() && pkg.HasKeylessConfig() {
		return errors.New("cannot use publicKey together with keyless verification options; specify one or the other")
	}
	if pkg.HasKeylessConfig() {
		kv := pkg.KeylessVerification
		if kv.CertificateIdentity != "" && kv.CertificateIdentityRegexp != "" {
			return errors.New("certificateIdentity and certificateIdentityRegexp are mutually exclusive; specify one or the other")
		}
		if kv.CertificateOIDCIssuer != "" && kv.CertificateOIDCIssuerRegexp != "" {
			return errors.New("certificateOIDCIssuer and certificateOIDCIssuerRegexp are mutually exclusive; specify one or the other")
		}
		if !pkg.HasCertificateIdentityConfig() {
			return errors.New("keyless verification requires certificateIdentity or certificateIdentityRegexp")
		}
		if !pkg.HasCertificateOIDCIssuerConfig() {
			return errors.New("keyless verification requires certificateOIDCIssuer or certificateOIDCIssuerRegexp")
		}
	}
	return nil
}

// BuildVerifyBlobOptions builds VerifyBlobOptions from a package's signing configuration.
// Writes any inline key/trusted-root content to files in tmpDir (caller owns cleanup).
// Returns an error if both publicKey and keyless fields are specified together.
// Returns nil if no signing configuration is present.
func BuildVerifyBlobOptions(pkg types.Package, tmpDir string) (*signing.VerifyBlobOptions, error) {
	if err := ValidateVerifyBlobConfig(pkg); err != nil {
		return nil, err
	}

	if pkg.HasPublicKey() {
		keyPath := filepath.Join(tmpDir, config.PublicKeyFile)
		if err := os.WriteFile(keyPath, []byte(pkg.PublicKey), helpers.ReadWriteUser); err != nil {
			return nil, err
		}
		return VerifyBlobOptionsFromKey(keyPath), nil
	}

	if pkg.HasKeylessConfig() {
		kv := pkg.KeylessVerification
		opts := signing.DefaultVerifyBlobOptions()
		opts.CommonVerifyOptions.IgnoreTlog = kv.InsecureIgnoreTlog
		opts.CommonVerifyOptions.UseSignedTimestamps = kv.UseSignedTimestamps
		opts.CertVerify.CertIdentity = kv.CertificateIdentity
		opts.CertVerify.CertIdentityRegexp = kv.CertificateIdentityRegexp
		opts.CertVerify.CertOidcIssuer = kv.CertificateOIDCIssuer
		opts.CertVerify.CertOidcIssuerRegexp = kv.CertificateOIDCIssuerRegexp
		if kv.TrustedRoot != "" {
			rootPath := filepath.Join(tmpDir, config.TrustedRootFile)
			if err := os.WriteFile(rootPath, []byte(kv.TrustedRoot), helpers.ReadWriteUser); err != nil {
				return nil, err
			}
			opts.CommonVerifyOptions.TrustedRootPath = rootPath
		}
		return &opts, nil
	}

	return nil, nil
}

// resolveVerifyBlobOptions returns the provided options if non-nil, otherwise returns defaults.
func resolveVerifyBlobOptions(opts *signing.VerifyBlobOptions) signing.VerifyBlobOptions {
	if opts != nil {
		return *opts
	}
	return signing.DefaultVerifyBlobOptions()
}

// GetPkgSource returns the normalized remote or local source path for a package
func GetPkgSource(pkg types.Package, arch string, srcDir string) (string, error) {
	if pkg.Repository != "" {
		source := fmt.Sprintf("oci://%s:%s", pkg.Repository, pkg.Ref)
		if strings.Contains(pkg.Ref, "@sha256:") {
			source = fmt.Sprintf("oci://%s:%s", pkg.Repository, pkg.Ref)
		}
		return source, nil
	}

	source, err := GetPkgPath(pkg, arch, srcDir)
	if err != nil {
		return "", err
	}
	return source, nil
}

// GetPkgPath returns the normalized path for a local package
func GetPkgPath(pkg types.Package, arch string, manifestPath string) (string, error) {
	manifestDir, err := NormalizeDir(manifestPath)
	if err != nil {
		return "", fmt.Errorf("manifest path: %w", err)
	}
	// 1. Resolve pkg.Path relative to the manifest directory.
	base := pkg.Path
	if !filepath.IsAbs(base) {
		base = filepath.Join(manifestDir, base)
	}

	// 2. Canonicalise to eliminate "." / "..".
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", base, err)
	}

	// 3. Decide the final file name (or reuse if already a tarball).
	if strings.HasSuffix(absBase, ".tar.zst") {
		return absBase, nil
	}

	packageSuffix := ".tar.zst"
	if pkg.Flavor != "" {
		packageSuffix = fmt.Sprintf("-%s.tar.zst", pkg.Flavor)
	}

	var fileName string
	if pkg.Name == "init" {
		fileName = fmt.Sprintf("zarf-%s-%s-%s%s", pkg.Name, arch, pkg.Ref, packageSuffix)
	} else {
		fileName = fmt.Sprintf("zarf-package-%s-%s-%s%s", pkg.Name, arch, pkg.Ref, packageSuffix)
	}

	return filepath.Join(absBase, fileName), nil
}

// NormalizeDir returns the directory path for the file/dir path specified
func NormalizeDir(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// The path hasn't been created yet. Assume caller passed a directory
			return path, nil
		}
		return "", err
	}

	// Regular file → return its parent directory.
	if info.Mode().IsRegular() {
		return filepath.Dir(path), nil
	}

	// Directory → already good.
	if info.IsDir() {
		return path, nil
	}

	// Anything else (socket, device, etc.) is unexpected.
	return "", fmt.Errorf("path %q is neither file nor directory", path)
}

type unit struct {
	name string
	size float64
}

var (
	gigabyte = unit{
		name: "GB",
		size: 1000000000,
	}
	megabyte = unit{
		name: "MB",
		size: 1000000,
	}
	kilobyte = unit{
		name: "KB",
		size: 1000,
	}
	unitByte = unit{
		name: "Byte",
	}
)

// RoundUp rounds a float64 to the given number of decimal places.
func RoundUp(input float64, places int) float64 {
	pow := math.Pow(10, float64(places))
	digit := pow * input
	round := math.Ceil(digit)
	return round / pow
}

// ByteFormat formats a number of bytes into a human-readable string.
func ByteFormat(in float64, precision int) string {
	if precision <= 0 {
		precision = 1
	}

	var v float64
	var u string

	// https://www.techtarget.com/searchstorage/definition/mebibyte-MiB
	switch {
	case gigabyte.size <= in:
		v = RoundUp(in/gigabyte.size, precision)
		u = gigabyte.name
	case megabyte.size <= in:
		v = RoundUp(in/megabyte.size, precision)
		u = megabyte.name
	case kilobyte.size <= in:
		v = RoundUp(in/kilobyte.size, precision)
		u = kilobyte.name
	default:
		v = in
		u = unitByte.name
	}

	// NOTE(mkcp): Negative bytes are nonsense, but it's more robust for inputs without erroring.
	if v < -1 || 1 < v {
		u += "s"
	}

	vFmt := strconv.FormatFloat(v, 'f', precision, 64)
	return vFmt + " " + u
}

// RenderProgressBarForLocalDirWrite creates a progress bar that continuously tracks the progress of writing files to a local directory and all of its subdirectories.
// NOTE: This function runs infinitely until either completeChan or errChan is triggered, this function should be run in a goroutine while a different thread/process is writing to the directory.
func RenderProgressBarForLocalDirWrite(filepath string, expectedTotal int64, completeChan chan error, updateText string, successText string) {
	// Create a progress bar
	title := fmt.Sprintf("%s (%s of %s)", updateText, ByteFormat(float64(0), 2), ByteFormat(float64(expectedTotal), 2))
	progressBar := message.NewProgressBar(expectedTotal, title)

	for {
		select {
		case err := <-completeChan:
			if err == nil {
				// Send success message
				progressBar.Successf("%s (%s)", successText, ByteFormat(float64(expectedTotal), 2))
				completeChan <- nil
				return
			} else {
				if err := progressBar.Close(); err != nil {
					message.Debugf("unable to close progress bar: %s", err.Error())
				}
				completeChan <- nil
				return
			}
		default:
			// Read the directory size
			currentBytes, dirErr := helpers.GetDirSize(filepath)
			if dirErr != nil {
				message.Debugf("unable to get updated progress: %s", dirErr.Error())
				time.Sleep(200 * time.Millisecond)
				continue
			}

			// Update the progress bar with the current size
			title := fmt.Sprintf("%s (%s of %s)", updateText, ByteFormat(float64(currentBytes), 2), ByteFormat(float64(expectedTotal), 2))
			progressBar.Update(currentBytes, title)
			time.Sleep(200 * time.Millisecond)
		}
	}
}

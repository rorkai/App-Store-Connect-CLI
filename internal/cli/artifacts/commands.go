package artifacts

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/artifacts"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// NewIPAInfoCommand prints an offline IPA manifest, built on d.
func NewIPAInfoCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("ipa-info", flag.ExitOnError)
	path := fs.String("path", "", "Path to an .ipa")
	shared.BindFlagAlias(fs, "ipa", "path")
	includePrivacyManifests := fs.Bool("include-privacy-manifests", false, "Inventory packaged privacy manifests and their owning bundles")
	includeEntitlements := fs.Bool("include-entitlements", false, "Include the embedded profile entitlements map")
	includeProfile := fs.Bool("include-profile", false, "Include the embedded profile summary")
	verifySignature := fs.Bool("verify-signature", false, "Verify the main executable's code signature and certificate chain offline; exits 1 unless valid")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "ipa-info",
		ShortUsage: "asc ipa-info --path PATH [--include-entitlements] [--include-profile] [--include-privacy-manifests] [--verify-signature]",
		ShortHelp:  "Inspect a local IPA without contacting App Store Connect.",
		LongHelp: `Inspect a local IPA and print bundle identity, signer identity, nested bundles, and optional profile fields.

The command does not upload the artifact or call Apple. An unreadable archive or an IPA without an embedded profile exits 1 after writing a receipt.
Status readable means metadata was parsed. Status unsigned means no embedded profile was found; it is not a code-signature verdict.
codeSignature classifies the main executable's embedded code signature as signed, ad-hoc, unsigned, or unreadable. For a universal binary, codeSignature and signer describe the slice stored first.
signer describes the leaf certificate in a signed executable's CMS signature and is null otherwise. teamId comes from that certificate, or from the embedded profile when no certificate provides one.
architectures lists every slice of the main executable in universal header order, with cpuType, cpuSubtype, the lipo arch name, codeSignature, and signer; a thin executable has one entry.
signerConsistent is true when every slice has the same codeSignature and signer certificate. A false value prints a warning to stderr and does not change the exit code.
An unreadable code signature prints a warning to stderr and does not change the exit code.

With --include-privacy-manifests, privacyManifests lists each packaged PrivacyInfo.xcprivacy, its nearest enclosing app, extension, framework or resource bundle, and its declarations. Bundle IDs are read from that owner, never inherited from a containing framework. Missing IDs stay omitted.
The inventory does not establish collection behavior or compliance. Malformed or unsafe entries make complete false and exit 1 after the receipt; declarations are not validated against Apple requirements. No archive files are extracted or symlinks followed.

Without --verify-signature, signatures and certificate chains are not verified and signatureVerification is not-verified.
With --verify-signature, the check runs offline, with no network or revocation checks. Trust is anchored at the embedded Apple Root CA and Apple Root CA - G3; the embedded WWDR G3, G5, and G6 and Developer ID intermediates and the certificates in the signature complete the chain. It verifies:
  - the CMS signature over the primary code directory, and that alternate code directories are listed in its signed CDHashes
  - every code directory's page hashes for the slice stored first, and the hashes of the embedded requirements, entitlements, and launch-constraint blobs, Info.plist, and _CodeSignature/CodeResources, each of which must be sealed when present and present when sealed
  - that the signer chains to an Apple root at the current time. Signing times in the signature are not trusted, and secure timestamps are not evaluated, so a signature whose certificate has since expired reports expired
  - that the signer is a code-signing certificate, identified by its Apple type markers and codeSigning extended key usage: Apple Development, Apple Distribution, iPhone Developer, iPhone Distribution, Mac Development, Mac App Distribution, Developer ID Application, or Apple's own App Store and platform signing. Any other leaf, including an installer certificate or one whose type is not recognized, is untrusted-chain, and signatureVerificationDetail names the detected type
It does not verify nested bundles, other slices of a universal binary, the resource files CodeResources lists, or the embedded profile. SHA-1 certificate signatures are not accepted.
signatureVerification is then valid, invalid, untrusted-chain (including ad-hoc signatures), expired, or unsupported, and signatureVerificationDetail explains it. Any result other than valid exits 1 after writing the receipt.

Examples:
  asc ipa-info --path ./App.ipa --output json
  asc ipa-info --path ./App.ipa --include-profile --include-entitlements --output json
  asc ipa-info --path ./App.ipa --verify-signature --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			return runArtifactInfo(ctx, d, artifactInfoConfig{
				Kind:                    "ipa-info",
				IncludePrivacyManifests: *includePrivacyManifests,
				Path:                    *path,
				IncludeEntitlements:     *includeEntitlements,
				IncludeProfile:          *includeProfile,
				VerifySignature:         *verifySignature,
				Output:                  *output.Output,
				Pretty:                  *output.Pretty,
			})
		},
	}
}

// NewPKGInfoCommand prints an offline flat package or product archive
// manifest, built on d.
func NewPKGInfoCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("pkg-info", flag.ExitOnError)
	path := fs.String("path", "", "Path to a flat component package or product archive .pkg")
	verifySignature := fs.Bool("verify-signature", false, "Verify the package signature and certificate chain offline; exits 1 unless valid")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "pkg-info",
		ShortUsage: "asc pkg-info --path PATH [--verify-signature]",
		ShortHelp:  "Inspect a local flat package or product archive without contacting Apple.",
		LongHelp: `Inspect a local flat xar .pkg and print the product identifier, version, install location, component bundle identifiers, and signer identity.

A flat component package is read from its PackageInfo. A product archive, such as productbuild or Xcode writes for the Mac App Store, is read from its Distribution and the PackageInfo of each embedded component package.
For a product archive, productId, version, minimumOSVersion, and hostArchitectures come from the Distribution, and components lists each embedded component package.
The primary component is the one whose pkg-ref matches the product identifier, or else the first embedded one. bundleId, buildNumber, and platforms come from the app Info.plist in its payload, falling back to its PackageInfo.
The app Info.plist is read from a gzip, bzip2, or uncompressed cpio payload in memory, with the same scan and compression-ratio limits as ipa-info. When it cannot be read, or another component is unreadable, a warning is printed to stderr and the exit code is unchanged.

The command does not expand the package onto disk or call Apple. An unreadable package exits 1 after writing a receipt.
Status readable means PackageInfo was parsed, or for a product archive the Distribution and the primary component's PackageInfo. packageSignature is signed, unsigned, or unreadable, based on the certificates in the package's table of contents.
signer describes the first listed signing certificate and is null for an unsigned package. An unsigned package still exits 0.
Signature fields are also reported on an unreadable receipt when the table of contents was read.
An unreadable package signature prints a warning to stderr and does not change the exit code.
signer.developerIdAuthorityStatus is set for a Developer ID signer: affected when signer.issuerOrganizationalUnit is Apple Certification Authority, the authority that expires on February 1, 2027, and not-affected when it is G2. An affected package no longer installs from that date, so it prints a warning to stderr; the exit code does not change.

Without --verify-signature, package signatures and certificate chains are not verified and signatureVerification is not-verified.
With --verify-signature, the check runs offline, with no network or revocation checks. Trust is anchored at the embedded Apple Root CA and Apple Root CA - G3; the embedded WWDR G3, G5, and G6 and Developer ID intermediates and the certificates in the table of contents complete the chain. It verifies:
  - that the checksum stored in the heap matches the compressed table of contents
  - the RSA signature over that checksum
  - the payload of every file the signed table of contents lists with heap data, including the members of each component package in a product archive: its bytes are read from exactly the recorded heap offset and length and hashed with the recorded archived-checksum algorithm (sha1, sha256, sha384, sha512, or md5). A mismatch, missing checksum, or range outside the package or overlapping another file is invalid, and signatureVerificationDetail names the file path; any other checksum algorithm is unsupported
  - that the first listed certificate chains to an Apple root at the current time. The table of contents creation time is not trusted, so a package whose certificate has since expired reports expired
  - that the signer is an installer certificate, identified by its Apple type markers and installer extended key usage: Developer ID Installer, Mac Installer Distribution (3rd Party Mac Developer Installer), or Apple's own package signing. Any other leaf, including a code-signing certificate or one whose type is not recognized, is untrusted-chain, and signatureVerificationDetail names the detected type
It does not verify a CMS x-signature or extended-attribute checksums, which pkgutil --check-signature also ignores. A package with only an x-signature is unsupported. SHA-1 certificate signatures are not accepted.
signatureVerification is then valid, invalid, untrusted-chain, expired, or unsupported, and signatureVerificationDetail explains it. Any result other than valid exits 1 after writing the receipt.

Examples:
  asc pkg-info --path ./App.pkg --output json
  asc pkg-info --path ./App.pkg --verify-signature --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			return runArtifactInfo(ctx, d, artifactInfoConfig{
				Kind:            "pkg-info",
				Path:            *path,
				VerifySignature: *verifySignature,
				Output:          *output.Output,
				Pretty:          *output.Pretty,
			})
		},
	}
}

type artifactInfoConfig struct {
	IncludePrivacyManifests bool
	Kind                    string
	Path                    string
	IncludeEntitlements     bool
	IncludeProfile          bool
	VerifySignature         bool
	Output                  string
	Pretty                  bool
}

func runArtifactInfo(ctx context.Context, d *shared.Deps, config artifactInfoConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := strings.TrimSpace(config.Path)
	if path == "" {
		return d.RequiredFlagError("--path", config.Kind+": --path is required")
	}
	if _, err := shared.ValidateOutputFormat(config.Output, config.Pretty); err != nil {
		return d.UsageErr(err)
	}
	unreadable := func(err error, contentCode shared.DiagnosticCode) error {
		if printErr := d.PrintOutput(unreadableReceipt(config.Kind, path, config.VerifySignature), config.Output, config.Pretty); printErr != nil {
			return printErr
		}
		return shared.ClassifyLocalFileError(fmt.Errorf("%s: %w", config.Kind, err), "--path", contentCode)
	}
	file, err := rootfs.OpenFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = shared.NewErrorWithCause(fmt.Errorf("--path file not found: %q", path), err)
		}
		return unreadable(err, shared.DiagnosticInvalidInput)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return unreadable(err, "")
	}
	switch config.Kind {
	case "ipa-info":
		manifest, inspectErr := artifacts.InspectIPAWithOptions(file, info.Size(), artifacts.IPAOptions{
			IncludePrivacyManifests: config.IncludePrivacyManifests,
			IncludeEntitlements:     config.IncludeEntitlements,
			IncludeProfile:          config.IncludeProfile,
			VerifySignature:         config.VerifySignature,
		})
		receipt := ipaReceipt(path, manifest)
		if printErr := d.PrintOutput(receipt, config.Output, config.Pretty); printErr != nil {
			return printErr
		}
		if manifest.CodeSignatureError != "" {
			fmt.Fprintf(d.IO.ErrOut, "Warning: ipa-info: code signature is unreadable: %s\n", manifest.CodeSignatureError)
		}
		if manifest.SignerConsistent != nil && !*manifest.SignerConsistent {
			fmt.Fprintf(d.IO.ErrOut, "Warning: ipa-info: architecture slices are not signed consistently: %s\n", architectureSignatureSummary(manifest.Architectures))
		}
		if inspectErr != nil {
			return inspectError(config.Kind, inspectErr)
		}
		if manifest.Status != "readable" {
			return shared.WithDiagnostic(shared.NewValidationError(errors.New("ipa-info: IPA has no embedded profile; code signature was not verified")), shared.DiagnosticInvalidInput, "--path")
		}
		return verificationError(config.Kind, manifest.SignatureVerification)
	case "pkg-info":
		manifest, inspectErr := artifacts.InspectPKGWithOptions(file, info.Size(), artifacts.PKGOptions{VerifySignature: config.VerifySignature})
		receipt := pkgReceipt(path, manifest)
		if printErr := d.PrintOutput(receipt, config.Output, config.Pretty); printErr != nil {
			return printErr
		}
		if manifest.PackageSignatureError != "" {
			fmt.Fprintf(d.IO.ErrOut, "Warning: pkg-info: package signature is unreadable: %s\n", manifest.PackageSignatureError)
		}
		for _, warning := range manifest.Warnings {
			fmt.Fprintf(d.IO.ErrOut, "Warning: pkg-info: %s\n", warning)
		}
		if manifest.Signer != nil && manifest.Signer.DeveloperIDAuthorityStatus == artifacts.DeveloperIDAffected {
			fmt.Fprintf(d.IO.ErrOut, "Warning: pkg-info: signing certificate is from the Developer ID authority that expires on February 1, 2027; from that date this package will no longer install, so re-sign it with a certificate from %s\n", artifacts.DeveloperIDReplacementAuthority)
		}
		if inspectErr != nil {
			return inspectError(config.Kind, inspectErr)
		}
		if manifest.Status != "readable" {
			return fmt.Errorf("pkg-info: package is unreadable")
		}
		return verificationError(config.Kind, manifest.SignatureVerification)
	default:
		return fmt.Errorf("unknown artifact inspector %q", config.Kind)
	}
}

// inspectError classifies a failure caused by the artifact's contents as a
// validation error on --path and leaves inspector failures unclassified.
func inspectError(kind string, err error) error {
	wrapped := fmt.Errorf("%s: %w", kind, err)
	if errors.Is(err, artifacts.ErrInvalidArchive) {
		return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticFileInvalidFormat, "--path")
	}
	return wrapped
}

// verificationError fails a requested verification that did not come back valid.
func verificationError(kind string, verification *artifacts.SignatureVerification) error {
	if verification == nil || verification.Status == artifacts.VerificationValid {
		return nil
	}
	err := fmt.Errorf("%s: signature verification %s: %s", kind, verification.Status, verification.Detail)
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--path")
}

// verificationFields returns the receipt's signatureVerification and detail.
func verificationFields(verification *artifacts.SignatureVerification) (string, string) {
	if verification == nil {
		return "not-verified", ""
	}
	return verification.Status, verification.Detail
}

func ipaReceipt(path string, manifest artifacts.IPAManifest) *asc.ArtifactIPAInfo {
	status, detail := verificationFields(manifest.SignatureVerification)
	info := &asc.ArtifactIPAInfo{
		SignatureVerification:       status,
		SignatureVerificationDetail: detail,
		Path:                        path,
		BundleID:                    manifest.BundleID,
		Name:                        manifest.Name,
		Version:                     manifest.Version,
		BuildNumber:                 manifest.BuildNumber,
		MinimumOSVersion:            manifest.MinimumOSVersion,
		Platforms:                   manifest.Platforms,
		TeamID:                      manifest.TeamID,
		SignerCommonName:            manifest.SignerCommonName,
		Status:                      manifest.Status,
		NestedBundles:               make([]asc.ArtifactNestedBundle, 0, len(manifest.NestedBundles)),
		CodeSignature:               manifest.CodeSignature,
		Signer:                      signerReceipt(manifest.Signer),
		SignerConsistent:            manifest.SignerConsistent,
	}
	if manifest.PrivacyManifests != nil {
		info.PrivacyManifests = &asc.ArtifactPrivacyManifestInventory{Complete: manifest.PrivacyManifests.Complete, Manifests: []asc.ArtifactPrivacyManifest{}}
		for _, item := range manifest.PrivacyManifests.Manifests {
			info.PrivacyManifests.Manifests = append(info.PrivacyManifests.Manifests, asc.ArtifactPrivacyManifest{Path: item.Path, BundlePath: item.BundlePath, BundleKind: item.BundleKind, BundleID: item.BundleID, Declarations: item.Declarations, Error: item.Error})
		}
	}
	for _, architecture := range manifest.Architectures {
		info.Architectures = append(info.Architectures, asc.ArtifactArchitecture{
			CPUType:       architecture.CPUType,
			CPUSubtype:    architecture.CPUSubtype,
			Arch:          architecture.Arch,
			CodeSignature: architecture.CodeSignature,
			Signer:        signerReceipt(architecture.Signer),
		})
	}
	for _, nested := range manifest.NestedBundles {
		info.NestedBundles = append(info.NestedBundles, asc.ArtifactNestedBundle{
			BundleID: nested.BundleID,
			Name:     nested.Name,
			Path:     nested.Path,
		})
	}
	if manifest.Entitlements != nil {
		info.Entitlements = manifest.Entitlements
	}
	if manifest.Profile != nil {
		info.Profile = &asc.ArtifactProfileSummary{
			Name:           manifest.Profile.Name,
			UUID:           manifest.Profile.UUID,
			ExpirationDate: manifest.Profile.ExpirationDate,
			ProfileType:    manifest.Profile.ProfileType,
		}
	}
	return info
}

// architectureSignatureSummary describes each slice's signature for the
// inconsistent-signer warning.
func architectureSignatureSummary(architectures []artifacts.ArchitectureSignature) string {
	parts := make([]string, 0, len(architectures))
	for _, architecture := range architectures {
		switch {
		case architecture.Signer != nil:
			parts = append(parts, fmt.Sprintf("%s %s by %q (SHA-256 %s)", architecture.Arch, architecture.CodeSignature, architecture.Signer.CommonName, architecture.Signer.SHA256Fingerprint))
		case architecture.CodeSignatureError != "":
			parts = append(parts, fmt.Sprintf("%s %s (%s)", architecture.Arch, architecture.CodeSignature, architecture.CodeSignatureError))
		default:
			parts = append(parts, architecture.Arch+" "+architecture.CodeSignature)
		}
	}
	return strings.Join(parts, ", ")
}

func pkgReceipt(path string, manifest artifacts.PKGManifest) *asc.ArtifactPKGInfo {
	status, detail := verificationFields(manifest.SignatureVerification)
	info := &asc.ArtifactPKGInfo{
		SignatureVerification:       status,
		SignatureVerificationDetail: detail,
		Path:                        path,
		ProductID:                   manifest.ProductID,
		Version:                     manifest.Version,
		InstallLocation:             manifest.InstallLocation,
		BundleIDs:                   manifest.BundleIDs,
		BundleID:                    manifest.BundleID,
		BuildNumber:                 manifest.BuildNumber,
		MinimumOSVersion:            manifest.MinimumOSVersion,
		Platforms:                   manifest.Platforms,
		HostArchitectures:           manifest.HostArchitectures,
		SignerCommonName:            manifest.SignerCommonName,
		TeamID:                      manifest.TeamID,
		Status:                      manifest.Status,
		PackageSignature:            manifest.PackageSignature,
		Signer:                      signerReceipt(manifest.Signer),
	}
	for _, component := range manifest.Components {
		receipt := asc.ArtifactPKGComponent{
			Path:            component.Path,
			Identifier:      component.Identifier,
			Version:         component.Version,
			InstallLocation: component.InstallLocation,
			InstallKBytes:   component.InstallKBytes,
			BundleIDs:       component.BundleIDs,
			Primary:         component.Primary,
		}
		if app := component.App; app != nil {
			receipt.App = &asc.ArtifactPKGComponentApp{
				Path:             app.Path,
				BundleID:         app.BundleID,
				Name:             app.Name,
				Version:          app.Version,
				BuildNumber:      app.BuildNumber,
				MinimumOSVersion: app.MinimumOSVersion,
				Platforms:        app.Platforms,
			}
		}
		info.Components = append(info.Components, receipt)
	}
	return info
}

func signerReceipt(signer *artifacts.SignerIdentity) *asc.ArtifactSigner {
	if signer == nil {
		return nil
	}
	return &asc.ArtifactSigner{
		CommonName:                 signer.CommonName,
		TeamID:                     signer.TeamID,
		Organization:               signer.Organization,
		IssuerCommonName:           signer.IssuerCommonName,
		IssuerOrganizationalUnit:   signer.IssuerOrganizationalUnit,
		DeveloperIDAuthorityStatus: signer.DeveloperIDAuthorityStatus,
		SerialNumber:               signer.SerialNumber,
		NotBefore:                  signer.NotBefore,
		NotAfter:                   signer.NotAfter,
		SHA1Fingerprint:            signer.SHA1Fingerprint,
		SHA256Fingerprint:          signer.SHA256Fingerprint,
	}
}

func unreadableReceipt(kind, path string, verify bool) any {
	var verification *artifacts.SignatureVerification
	if verify {
		verification = &artifacts.SignatureVerification{Status: artifacts.VerificationUnsupported, Detail: "artifact could not be read"}
	}
	status, detail := verificationFields(verification)
	if kind == "pkg-info" {
		return &asc.ArtifactPKGInfo{
			SignatureVerification: status, SignatureVerificationDetail: detail, Path: path, Status: "unreadable",
		}
	}
	return &asc.ArtifactIPAInfo{SignatureVerification: status, SignatureVerificationDetail: detail, Path: path, Status: "unreadable"}
}

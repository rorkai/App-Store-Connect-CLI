#!/usr/bin/env bash
# Build the CLI and run the tests that need a native macOS or Windows host.
# Shared by PR, main, and release CI.
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: ci_native_checks.sh <macos|security-key|telemetry-windows|windows>" >&2
  exit 2
fi
export ASC_BYPASS_KEYCHAIN=1

macos() {
  # The deployment target must reach cgo through these flags, because they are
  # part of Go's build cache key.
  export CGO_CFLAGS="-O2 -g -mmacosx-version-min=13.0"
  export CGO_LDFLAGS="-O2 -g -mmacosx-version-min=13.0"
  go test -short ./internal/screenshots
  go test -short -count=1 ./internal/rootfs
  go test -short -count=1 ./internal/artifacts ./internal/secureopen
  go test -short -count=1 ./internal/auth -run 'Darwin'
  go test -short -count=1 ./internal/cli/certificates -run 'ACL|OwnerOnlyAtCreation|Darwin'
  go test -short -count=1 ./internal/xcode ./internal/distribution ./internal/cli/notarization
  go test -short -count=1 ./internal/cli/signing -run '^Test((Configure|Validate)Persistent|PersistentSigning|SigningKeychain|RunKeychain|SecurityUtilities|ParseKeychain|(Run|Parse|Validate|Remove|Recover|Verify|With|Install|Write|Classify)SigningRun|SigningRun|SigningPrivateKeys|ActiveSigningRun|UtilityFailure|ReadCodesignEntitlements|VerifyPackedSigningResignIPAProjects|SigningResign(AppClip|BundleID|Command|Output|Rebase|Invalid|Preflight|Operational))'
  go test -race -short -count=1 ./internal/keychainprompt
  MACOSX_DEPLOYMENT_TARGET=13.0 CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w" -o build/asc_dev_macos_arm64 .
  MACOSX_DEPLOYMENT_TARGET=13.0 CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 go build -ldflags="-s -w" -o build/asc_dev_macos_amd64 .
}

security_key() {
  brew install libfido2 pkg-config
  pkg-config --atleast-version=1.14.0 libfido2
  # Go's cache key includes explicit cgo flags, so include Homebrew's current library path.
  CGO_LDFLAGS="-O2 -g $(pkg-config --libs libfido2)"
  export CGO_ENABLED=1 GOMAXPROCS=4 GOFLAGS=-p=4 CGO_LDFLAGS
  go build -tags fido2 -ldflags="-s -w" -o build/asc_dev_fido2_macos .
  go test -race -tags fido2 -p=4 -parallel=4 -count=1 ./internal/securitykey ./internal/web ./internal/cli/web -run 'SecurityKey|SecurityChallenge|TwoFactorDelivery|TwoFactorPreference|SignCancelledBeforeDeviceDiscovery|DoesNotInheritReadAccess|RealSQLiteDatabase|PasswordPrompt|PasswordFromTerminal|TwoFactorPrompts|ControllingTTY'
}

telemetry_windows() {
  go test -short ./internal/telemetry
}

windows() {
  export CGO_ENABLED=0
  arch="$(go env GOARCH)"
  GOOS=windows GOARCH="$arch" go build -ldflags="-s -w" -o "build/asc_dev_windows_${arch}.exe" .
  GOMAXPROCS=1 go test -v -p=1 -parallel=1 -count=1 ./internal/workflow -run '^TestWorkflowEnv(Subprocess|CaseAmbiguity|OrderedInputs|LegacyResume)$'
  go test -count=1 ./internal/screenshots
  go test -short -count=1 ./internal/secureopen
  go test -short -count=1 -v ./internal/cli/shared -run '^(TestSafeWriteFileNoSymlink|TestPublishStagedFileNoReplace|TestWriteNewFileNoSymlink|TestCleanupIncompleteFile|TestDefaultDepsAbsIsFilepathAbsOnWindows|TestDepsAbsResolvesAgainstInjectedDirectoryOnWindows)'
  go test -short -count=1 ./internal/cli/certificates -run '^TestCreateCertificateExportStagingFileProtectsDACLAtCreation$'
  go test -short -count=1 ./internal/rootfs
  go test -short -count=1 ./internal/config -run '^TestUpdateAt'
  go test -short -count=1 ./internal/xcode -run '^TestSigningApplyUnsupportedOnWindowsLeavesProjectUntouched$'
  go test -short -count=1 ./internal/cli/xcode -run '^TestXcodeSigning(Plan|Apply)'
  ASC_WINDOWS_CREDENTIAL_SMOKE=1 ASC_WINDOWS_SMOKE_BINARY="../../../build/asc_dev_windows_${arch}.exe" go test -count=1 ./internal/cli/auth -run '^TestWindowsCredentialManagerNativeRoundTrip$'
}

mkdir -p build
output="$(mktemp)"
case "$1" in
  macos) macos 2>&1 | tee "$output" ;;
  security-key) security_key 2>&1 | tee "$output" ;;
  telemetry-windows) telemetry_windows 2>&1 | tee "$output" ;;
  windows) windows 2>&1 | tee "$output" ;;
  *) echo "unknown check: $1" >&2; exit 2 ;;
esac
if grep -F '[no tests to run]' "$output"; then
  echo "a go test -run pattern above matches no test" >&2
  exit 1
fi

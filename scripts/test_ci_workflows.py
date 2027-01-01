#!/usr/bin/env python3
"""Protect CI runner, build, artifact, and security-check contracts."""

import json
import os
import re
import shutil
import subprocess
import tempfile
import textwrap
from pathlib import Path

import ci_change_scope


ROOT = Path(__file__).resolve().parent.parent
PR_WORKFLOW = ROOT / ".github/workflows/pr-checks.yml"
MAIN_WORKFLOW = ROOT / ".github/workflows/main-branch.yml"
RELEASE_WORKFLOW = ROOT / ".github/workflows/release.yml"
WEBSITE_WORKFLOW = ROOT / ".github/workflows/website-checks.yml"
GOVULNCHECK_WORKFLOW = ROOT / ".github/workflows/govulncheck.yml"
DEPENDABOT_CONFIG = ROOT / ".github/dependabot.yml"
MAKEFILE = ROOT / "Makefile"
NATIVE_SCRIPT = ROOT / "scripts/ci_native_checks.sh"
DARWIN_CFLAGS = "CGO_CFLAGS='-O2 -g -mmacosx-version-min=13.0'"
DARWIN_LDFLAGS = "CGO_LDFLAGS='-O2 -g -mmacosx-version-min=13.0'"
DARWIN_TEST = f"{DARWIN_CFLAGS} {DARWIN_LDFLAGS} go test -short"
DARWIN_BUILD = f"{DARWIN_CFLAGS} CGO_ENABLED=1 {DARWIN_LDFLAGS}"
FIDO2 = "CGO_ENABLED=1 CGO_LDFLAGS='-O2 -g -lfido2' GOFLAGS=-p=4 GOMAXPROCS=4"
# Check name -> (PR job, runner, every command it runs with the environment that shapes it).
NATIVE_CHECKS = {
    "macos": ("build-macos", "macos-latest", [
        f"{DARWIN_TEST} ./internal/screenshots",
        f"{DARWIN_TEST} -count=1 ./internal/rootfs",
        f"{DARWIN_TEST} -count=1 ./internal/artifacts ./internal/secureopen",
        f"{DARWIN_TEST} -count=1 ./internal/auth -run Darwin",
        f"{DARWIN_TEST} -count=1 ./internal/cli/certificates -run 'ACL|OwnerOnlyAtCreation|Darwin'",
        f"{DARWIN_TEST} -count=1 ./internal/xcode ./internal/distribution ./internal/cli/notarization",
        f"{DARWIN_TEST} -count=1 ./internal/cli/signing"
        " -run '^Test((Configure|Validate)Persistent|PersistentSigning|SigningKeychain|RunKeychain|SecurityUtilities|ParseKeychain|(Run|Parse|Validate|Remove|Recover|Verify|With|Install|Write|Classify)SigningRun|SigningRun|SigningPrivateKeys|ActiveSigningRun|UtilityFailure|ReadCodesignEntitlements|VerifyPackedSigningResignIPAProjects|SigningResign(AppClip|BundleID|Command|Output|Rebase|Invalid|Preflight|Operational))'",
        f"{DARWIN_CFLAGS} {DARWIN_LDFLAGS} go test -race -short -count=1 ./internal/keychainprompt",
        *(
            f"{DARWIN_BUILD} GOARCH={arch} GOOS=darwin MACOSX_DEPLOYMENT_TARGET=13.0 go build '-ldflags=-s -w' -o build/asc_dev_macos_{arch} ."
            for arch in ("arm64", "amd64")
        ),
    ]),
    "security-key": ("build-security-key", "macos-latest", [
        "brew install libfido2 pkg-config",
        "pkg-config --atleast-version=1.14.0 libfido2",
        "pkg-config --libs libfido2",
        f"{FIDO2} go build -tags fido2 '-ldflags=-s -w' -o build/asc_dev_fido2_macos .",
        # cmdtest would take minutes to compile here, and Linux runs all of it.
        f"{FIDO2} go test -race -tags fido2 -p=4 -parallel=4 -count=1 ./internal/securitykey ./internal/web ./internal/cli/web"
        " -run 'SecurityKey|SecurityChallenge|TwoFactorDelivery|TwoFactorPreference|SignCancelledBeforeDeviceDiscovery"
        "|DoesNotInheritReadAccess|RealSQLiteDatabase|PasswordPrompt|PasswordFromTerminal|TwoFactorPrompts|ControllingTTY'",
    ]),
    "telemetry-windows": ("telemetry-windows-tests", "windows-latest", ["go test -short ./internal/telemetry"]),
    "windows": ("build-windows", "windows-latest", [
        "CGO_ENABLED=0 GOARCH=amd64 GOOS=windows go build '-ldflags=-s -w' -o build/asc_dev_windows_amd64.exe .",
        "CGO_ENABLED=0 GOMAXPROCS=1 go test -v -p=1 -parallel=1 -count=1 ./internal/workflow"
        " -run '^TestWorkflowEnv(Subprocess|CaseAmbiguity|OrderedInputs|LegacyResume)$'",
        "CGO_ENABLED=0 go test -count=1 ./internal/screenshots",
        "CGO_ENABLED=0 go test -short -count=1 ./internal/secureopen",
        "CGO_ENABLED=0 go test -short -count=1 -v ./internal/cli/shared"
        " -run '^(TestSafeWriteFileNoSymlink|TestPublishStagedFileNoReplace|TestWriteNewFileNoSymlink|TestCleanupIncompleteFile"
        "|TestDefaultDepsAbsIsFilepathAbsOnWindows|TestDepsAbsResolvesAgainstInjectedDirectoryOnWindows)'",
        "CGO_ENABLED=0 go test -short -count=1 ./internal/cli/certificates -run '^TestCreateCertificateExportStagingFileProtectsDACLAtCreation$'",
        "CGO_ENABLED=0 go test -short -count=1 ./internal/rootfs",
        "CGO_ENABLED=0 go test -short -count=1 ./internal/config -run '^TestUpdateAt'",
        "CGO_ENABLED=0 go test -short -count=1 ./internal/xcode -run '^TestSigningApplyUnsupportedOnWindowsLeavesProjectUntouched$'",
        "CGO_ENABLED=0 go test -short -count=1 ./internal/cli/xcode -run '^TestXcodeSigning(Plan|Apply)'",
        "ASC_WINDOWS_CREDENTIAL_SMOKE=1 ASC_WINDOWS_SMOKE_BINARY=../../../build/asc_dev_windows_amd64.exe CGO_ENABLED=0"
        " go test -count=1 ./internal/cli/auth -run '^TestWindowsCredentialManagerNativeRoundTrip$'",
    ]),
}


def assert_nix_cache_contract() -> None:
    workflow = (ROOT / ".github/workflows/nix.yml").read_text()
    for name in ("nix.yml", "autofix.yml"):
        content = (ROOT / ".github/workflows" / name).read_text()
        keys = re.findall(r"^\s+primary-key: (.*)", content, re.MULTILINE)
        assert keys, f"{name}: missing Nix cache key"
        for key in keys:
            inputs = re.search(r"hashFiles\((.*?)\)", key)
            assert inputs and "'go.mod'" in inputs.group(1), f"{name}: Go upgrades must invalidate the Nix cache"
    autofix = (ROOT / ".github/workflows/autofix.yml").read_text()
    assert "if: github.event.pull_request.user.login != 'dependabot[bot]'\n        uses: autofix-ci/action@" in autofix, (
        "autofix.yml: a commit on a Dependabot branch stops Dependabot from rebasing it"
    )
    build = job_block(workflow, "nix")
    assert "actions: write" not in build, "PR-controlled Nix builds must not receive Actions write permission"
    purge = job_block(workflow, "purge-cache")
    assert "if: github.event_name == 'push' && github.ref == 'refs/heads/main'" in purge
    assert "needs: nix" in purge, "purge only after the new cache has been saved"
    assert "actions: write" in purge
    assert "nix build" not in purge and "nix run" not in purge, "privileged cleanup must not execute build output"
    script = textwrap.dedent(purge.split("run: |\n", 1)[1])
    for has_current, is_latest in ((False, True), (True, True), (True, False)):
        with tempfile.TemporaryDirectory(prefix="asc-nix-cache-") as directory:
            root = Path(directory)
            caches = [
                {"id": 1, "key": "old", "created_at": "2026-01-01T00:00:00Z"},
                {"id": 3, "key": "newer", "created_at": "2026-01-03T00:00:00Z"},
                {"id": 4, "key": "current", "created_at": "2026-01-01T00:00:00Z"},
            ]
            if not has_current:
                caches = [cache for cache in caches if cache["key"] != "current"]
            if has_current:
                caches.append({"id": 2, "key": "current", "created_at": "2026-01-02T00:00:00Z"})
            (root / "caches.json").write_text(json.dumps([{"actions_caches": caches}]))
            gh = root / "gh"
            gh.write_text('#!/bin/sh\ncase "$*" in *git/ref/heads/main*) echo main-tip ;; *GET*) cat caches.json ;; *) printf "%s\\n" "$*" >> deletions ;; esac\n')
            gh.chmod(0o755)
            env = dict(os.environ, PATH=directory + os.pathsep + os.environ["PATH"],
                       CURRENT_KEY="current", CACHE_PREFIX="nix-Linux-", GITHUB_REPOSITORY="owner/repo",
                       GITHUB_SHA="main-tip" if is_latest else "old-tip")
            subprocess.run(["bash", "-euo", "pipefail", "-c", script], cwd=root, env=env, check=True)
            deletions = root / "deletions"
            actual = deletions.read_text() if deletions.exists() else ""
            expected = "".join(f"api --method DELETE repos/owner/repo/actions/caches/{cache_id}\n" for cache_id in (1, 4)) if has_current and is_latest else ""
            assert actual == expected, "purge must keep the current/newer caches and retain fallback after a failed save"


def assert_lint_timeout_budget() -> None:
    makefile = MAKEFILE.read_text()
    match = re.search(r"^GOLANGCI_LINT_TIMEOUT \?= (\d+)m$", makefile, re.MULTILINE)
    assert match, "Makefile must define the golangci-lint timeout in minutes"
    assert int(match.group(1)) >= 15, "full-module lint needs at least a 15-minute cold-run budget"


def assert_lint_covers_every_package() -> None:
    makefile = MAKEFILE.read_text()
    assert re.search(r"^LINT_PACKAGES \?= \./\.\.\.$", makefile, re.MULTILINE), "make lint must default to the whole module"
    assert re.search(r"golangci-lint run [^\n]*\$\(LINT_PACKAGES\);", makefile)
    main_lint = step_script(job_block(MAIN_WORKFLOW.read_text(), "lint"), "Run lint")
    assert main_lint.rstrip().splitlines()[-1] == "make lint", "main must lint the whole module"

    job = job_block(PR_WORKFLOW.read_text(), "lint")
    shards = re.search(r"\n        shard: \[(.*)\]\n", job)
    assert shards and "shell: bash" in job, "a go list failure must fail the lint shard"
    script = step_script(job, "Run lint")
    packages = [f"/src/p{index}" for index in range(7)]
    linted = []
    with tempfile.TemporaryDirectory(prefix="asc-lint-shards-") as directory:
        root = Path(directory)
        for name, body in (
            ("go", f'if [ "$1" = env ]; then echo "{root}"; else printf "%s\\n" {" ".join(packages)}; fi'),
            ("make", f'printf "%s\\n" "$@" > "{root}/arguments"'),
        ):
            (root / name).write_text(f"#!/bin/sh\n{body}\n")
            (root / name).chmod(0o755)
        env = dict(os.environ, PATH=directory + os.pathsep + os.environ["PATH"])
        for shard in shards.group(1).split(", "):
            subprocess.run(
                ["bash", "-euo", "pipefail", "-c", script.replace("${{ matrix.shard }}", shard)], env=env, check=True
            )
            target, selection = (root / "arguments").read_text().splitlines()
            assert target == "lint" and selection.startswith("LINT_PACKAGES=")
            linted += selection.removeprefix("LINT_PACKAGES=").split()
    assert sorted(linted) == packages, "the PR lint shards must cover every package exactly once"


def assert_go_toolchain_source() -> None:
    workflow_dir = ROOT / ".github/workflows"
    workflows = sorted([*workflow_dir.glob("*.yml"), *workflow_dir.glob("*.yaml")])
    assert_go_toolchain_workflows([(path, path.read_text()) for path in workflows])


def assert_go_toolchain_workflows(workflows: list[tuple[Path, str]]) -> None:
    setup_go_count = 0

    for path, workflow in workflows:
        assert "go-version:" not in workflow, f"{path}: source Go versions from go.mod"
        lines = workflow.splitlines()
        for index, line in enumerate(lines):
            uses = re.match(r"^(\s*)(-\s*)?uses:\s*(.*?)\s*$", line)
            if not uses:
                continue
            uses_value = normalize_yaml_scalar(uses.group(3))
            if not uses_value.startswith("actions/setup-go@") or uses_value == "actions/setup-go@":
                continue

            setup_go_count += 1
            uses_indent = len(uses.group(1)) + len(uses.group(2) or "")
            assert setup_go_step_uses_go_mod(lines[index + 1 :], uses_indent), (
                f"{path}: every setup-go step must source go.mod"
            )

    assert setup_go_count > 0, "expected at least one setup-go step"


def normalize_yaml_scalar(value: str) -> str:
    scalar = value.strip()
    quote = ""
    escaped = False
    index = 0

    while index < len(scalar):
        char = scalar[index]
        if quote == '"':
            if escaped:
                escaped = False
            elif char == "\\":
                escaped = True
            elif char == quote:
                quote = ""
        elif quote == "'":
            if char == quote:
                if index + 1 < len(scalar) and scalar[index + 1] == quote:
                    index += 1
                else:
                    quote = ""
        elif char in {'"', "'"}:
            quote = char
        elif char == "#" and (index == 0 or scalar[index - 1].isspace()):
            scalar = scalar[:index].rstrip()
            break
        index += 1

    if len(scalar) >= 2 and scalar[0] == scalar[-1] and scalar[0] in {'"', "'"}:
        scalar = scalar[1:-1]
        if value.strip().startswith("'"):
            scalar = scalar.replace("''", "'")
    return scalar


def setup_go_step_uses_go_mod(lines: list[str], uses_indent: int) -> bool:
    for index, line in enumerate(lines):
        if line.strip() and len(line) - len(line.lstrip()) < uses_indent:
            return False

        match = re.match(r"^(\s*)with:\s*$", line)
        if not match or len(match.group(1)) != uses_indent:
            continue

        input_indent = 0
        for setting in lines[index + 1 :]:
            if not setting.strip() or setting.lstrip().startswith("#"):
                continue
            setting_indent = len(setting) - len(setting.lstrip())
            if setting_indent <= uses_indent:
                break
            if input_indent == 0:
                input_indent = setting_indent
            if setting_indent != input_indent:
                continue

            go_version_file = re.match(r"^\s*go-version-file:\s*(.*?)\s*$", setting)
            if go_version_file and normalize_yaml_scalar(go_version_file.group(1)) == "go.mod":
                return True
        return False
    return False


def assert_go_toolchain_source_accepts_normalized_scalars() -> None:
    valid_workflow = """jobs:
  test:
    steps:
      - uses: "actions/setup-go@v6"
        with:
          go-version-file: "go.mod" # quoted source of truth
      - uses: actions/setup-go@v6
        with:
          go-version-file: go.mod # source of truth
"""
    assert_go_toolchain_workflows([(Path("normalized-scalars.yml"), valid_workflow)])


def assert_go_toolchain_source_rejects_step_local_violations() -> None:
    invalid_workflows = {
        "missing-before-valid.yml": """jobs:
  test:
    steps:
      - uses: "actions/setup-go@v6"
      - uses: actions/setup-go@v6
        with:
          go-version-file: go.mod
""",
        "comment-only.yml": """jobs:
  test:
    steps:
      - uses: actions/setup-go@v6
        with:
          go-version-file: # go.mod
""",
    }

    for filename, workflow in invalid_workflows.items():
        path = Path(filename)
        expected = f"{path}: every setup-go step must source go.mod"
        try:
            assert_go_toolchain_workflows([(path, workflow)])
        except AssertionError as error:
            if str(error) != expected:
                raise
        else:
            raise AssertionError(f"{filename} must fail: {expected}")


def assert_govulncheck_version_source() -> None:
    makefile = MAKEFILE.read_text()
    workflow = GOVULNCHECK_WORKFLOW.read_text()

    assert re.search(r"^GOVULNCHECK_VERSION \?= v\d+\.\d+\.\d+$", makefile, re.MULTILINE)
    assert "golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)" in makefile
    assert "run: make install-govulncheck" in workflow
    assert "golang.org/x/vuln/cmd/govulncheck@" not in workflow
    assert "govulncheck@latest" not in makefile


def job_block(workflow: str, job: str) -> str:
    marker = f"  {job}:\n"
    start = workflow.find(marker)
    if start < 0:
        raise AssertionError(f"missing job {job!r}")

    end = len(workflow)
    offset = start + len(marker)
    for line in workflow[offset:].splitlines(keepends=True):
        content = line.rstrip("\r\n")
        if content.startswith("  ") and not content.startswith("    ") and content.endswith(":"):
            end = offset
            break
        offset += len(line)
    return workflow[start:end]


FAKE_TOOL = """#!/usr/bin/env python3
import os, re, shlex, sys
name, args = os.path.basename(sys.argv[0]), sys.argv[1:]
if args == ["env", "GOARCH"]:
    sys.exit(print("amd64"))
shown = [f"{key}={shlex.quote(value)}" for key, value in sorted(os.environ.items())
         if re.match(r"CGO_|GO(?:ARCH|FLAGS|MAXPROCS|OS)$|MACOSX_|ASC_WINDOWS_", key)]
command = " ".join([*(shown if name == "go" else []), shlex.join([name, *args])])
with open(os.environ["FAKE_LOG"], "a") as log:
    log.write(command + "\\n")
if name == "go" and args[0] == "test" and os.environ.get("ASC_BYPASS_KEYCHAIN") != "1":
    sys.exit("go test without ASC_BYPASS_KEYCHAIN=1")
if "--libs" in args:
    print("-lfido2")
if os.environ.get("FAKE_NO_TESTS") and "-run" in args:
    print("ok  package 0.1s [no tests to run]")
sys.exit(1 if os.environ.get("FAKE_FAIL") == command else 0)
"""


def run_native_script(check: str, **extra: str) -> tuple[int, list[str]]:
    """Run the real script with fake tools, and return its exit code and commands."""
    with tempfile.TemporaryDirectory(prefix="asc-native-checks-") as directory:
        root = Path(directory)
        for tool in ("go", "brew", "pkg-config"):
            (root / tool).write_text(FAKE_TOOL)
            (root / tool).chmod(0o755)
        inherited = {key: value for key, value in os.environ.items() if not re.match(r"CGO_|GO|MACOSX_|ASC_", key)}
        env = {**inherited, "PATH": directory + os.pathsep + os.environ["PATH"], "FAKE_LOG": str(root / "log"), **extra}
        result = subprocess.run(["bash", str(NATIVE_SCRIPT), check], cwd=root, env=env, capture_output=True, check=False)
        log = root / "log"
        return result.returncode, log.read_text().splitlines() if log.exists() else []


def assert_native_script_contract() -> None:
    for check, (_, _, commands) in NATIVE_CHECKS.items():
        code, actual = run_native_script(check)
        assert (code, actual) == (0, commands), f"{check} exited {code} after running:\n" + "\n".join(actual)
        for command in commands:
            code, _ = run_native_script(check, FAKE_FAIL=command)
            assert code != 0, f"{check} must fail when this fails: {command}"
        if any(" -run " in command for command in commands):
            code, _ = run_native_script(check, FAKE_NO_TESTS="1")
            assert code != 0, f"{check} must fail when a -run pattern matches no test"
    assert run_native_script("unknown")[0] != 0


def go_dependencies(packages: set[str], goos: str, tags: str) -> set[str]:
    """Module-relative directories of everything the packages' tests build against."""
    listing = subprocess.run(
        ["go", "list", "-test", "-deps", f"-tags={tags}", "-f", "{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}",
         *(f"./{package}" for package in sorted(packages))],
        cwd=ROOT, env={**os.environ, "GOOS": goos, "CGO_ENABLED": "1" if goos == "darwin" else "0"}, check=True, capture_output=True, text=True,
    ).stdout
    return {Path(line).relative_to(ROOT).as_posix() for line in listing.splitlines() if line}


def assert_native_selection_covers_tested_packages() -> None:
    """A PR that edits code beneath a native test must run it, or the package must be listed as neutral."""
    for check, (job, runner, commands) in NATIVE_CHECKS.items():
        tested = set(re.findall(r"\./(internal/[a-z0-9/]+)", " ".join(commands)))
        listed = ci_change_scope.NATIVE_CHECK_PACKAGES[check]
        missing = {package for package in tested if not ci_change_scope.within(package + "/", listed)}
        missing |= {
            package
            for package in go_dependencies(
                tested, "darwin" if runner == "macos-latest" else "windows", "fido2" if check == "security-key" else ""
            )
            if not ci_change_scope.within(package + "/", listed | ci_change_scope.NATIVE_NEUTRAL_PACKAGES)
        }
        assert not missing, f"scripts/ci_change_scope.py: {check} must also cover {sorted(missing)}"
        # The Windows credential smoke runs the built CLI, which the graph above cannot see.
        entry_points = {"cmd/run.go", "internal/cli/registry/registry.go"} if check == "windows" else set()
        assert all(check in ci_change_scope.native_checks([path]) for path in entry_points), f"{check} must cover the CLI entry points"
        block = job_block(PR_WORKFLOW.read_text(), job)
        if runner == "windows-latest":
            assert "runs-on: ${{ matrix.runner }}" in block
            assert all(name in block for name in (runner, "windows-11-arm")), f"{job} must run on x64 and ARM64"
        else:
            assert f"runs-on: {runner}" in block
        telemetry = "needs.changes.outputs.scope == 'telemetry' || " if check == "telemetry-windows" else ""
        assert f"    if: {telemetry}contains(needs.changes.outputs.native_checks, '\"{check}\"')\n" in block
        main_workflow = MAIN_WORKFLOW.read_text()
        assert f"run: bash scripts/ci_native_checks.sh {check}\n" in block
        if check == "telemetry-windows":
            main_command = f"run: bash scripts/ci_native_checks.sh {check}\n" in job_block(main_workflow, job)
        else:
            main_command = f"command: bash scripts/ci_native_checks.sh {check}\n" in job_block(main_workflow, "build-platforms")
        assert main_command, f"main must run {check}"
    changes = job_block(PR_WORKFLOW.read_text(), "changes")
    every = json.dumps(sorted(ci_change_scope.NATIVE_CHECK_PACKAGES), separators=(",", ":"))
    assert f"'native_checks={every}'" in changes, "a PR that changes CI itself must run every native check"
    assert "native_checks: ${{ steps.scope.outputs.native_checks }}" in changes


def assert_release_runs_native_checks() -> None:
    release = RELEASE_WORKFLOW.read_text()
    native = job_block(release, "native-checks")
    for check, (_, runner, _) in NATIVE_CHECKS.items():
        # quality-tests already runs the whole suite on macOS.
        for name in (runner, "windows-11-arm") if runner == "windows-latest" else (runner,):
            assert (f"- check: {check}\n            runner: {name}\n" in native) == (check != "macos")
    assert "CHECK: ${{ matrix.check }}\n" in native
    assert "ref: ${{ github.workflow_sha }}\n          path: workflow-source\n" in native
    script = step_script(native, "Run native checks")

    def run(source_has_script: bool, exit_code: int = 0) -> tuple[int, str]:
        with tempfile.TemporaryDirectory(prefix="asc-release-native-") as directory:
            root = Path(directory)
            copies = [root / "workflow-source/scripts/ci_native_checks.sh"]
            if source_has_script:
                copies.append(root / "scripts/ci_native_checks.sh")
            for copy in copies:
                copy.parent.mkdir(parents=True, exist_ok=True)
                copy.write_text(f'echo "{copy.relative_to(root)} $1" >> log\nexit {exit_code}\n')
            result = subprocess.run(["bash", "-e", "-c", script], cwd=root, env={**os.environ, "CHECK": "windows"}, capture_output=True, check=False)
            return result.returncode, (root / "log").read_text()

    # A release source runs its own checks; one that predates the script must still run them.
    assert run(True) == (0, "scripts/ci_native_checks.sh windows\n")
    assert run(False) == (0, "workflow-source/scripts/ci_native_checks.sh windows\n")
    assert run(True, 1)[0] != 0 and run(False, 1)[0] != 0, "a failing native check must fail the release"


def assert_pr_gates_enforce_selected_native_checks() -> None:
    """Run the real gate scripts: skipping is fine only for a check that was not selected."""
    workflow = PR_WORKFLOW.read_text()
    native_jobs = {check: job for check, (job, _, _) in NATIVE_CHECKS.items()}
    required = {
        "full": {"build-linux", "unit-test-shards"},
        "telemetry": {"ordinary-build", "telemetry-linux-tests", "telemetry-windows-tests"},
        "docs": set(), "wall": set(), "website": set(),
    }
    gates = {}
    for gate, step in (("build", "Verify selected builds"), ("unit-tests", "Verify selected tests")):
        block = job_block(workflow, gate)
        assert "if: always()" in block and "NATIVE_CHECKS: ${{ needs.changes.outputs.native_checks }}\n" in block
        needs = re.search(r"needs: \[(.*)\]", block)
        assert needs is not None
        gates[gate] = (set(needs.group(1).split(", ")) - {"changes"}, step_script(block, step))

    def passes(gate: str, scope: str, native: str, results: dict[str, str], changes: str = "success") -> bool:
        values = {f"needs.{job}.result": result for job, result in results.items()}
        values |= {"needs.changes.result": changes, "needs.changes.outputs.scope": scope}
        script = re.sub(r"\$\{\{ (.*?) \}\}", lambda match: values[match.group(1)], gates[gate][1])
        return subprocess.run(
            ["bash", "-e", "-c", script], env={**os.environ, "NATIVE_CHECKS": native}, capture_output=True, check=False
        ).returncode == 0

    for gate, (jobs, _) in gates.items():
        for scope, always in required.items():
            for native in ([], *([check] for check in native_jobs), list(native_jobs)):
                selected = (always | {native_jobs[check] for check in native}) & jobs
                healthy = {job: "success" if job in selected else "skipped" for job in jobs}
                encoded = json.dumps(native, separators=(",", ":"))
                assert passes(gate, scope, encoded, healthy), f"{gate} rejects a healthy {scope} run selecting {encoded}"
                # Docs, Wall, and website changes select no Go job, so unit-tests has nothing to verify there.
                if gate == "unit-tests" and scope in {"docs", "wall", "website"}:
                    continue
                for job in selected:
                    for outcome in ("failure", "cancelled", "skipped", ""):
                        assert not passes(gate, scope, encoded, {**healthy, job: outcome}), (
                            f"{gate} accepts {job}={outcome!r} for a {scope} run selecting {encoded}"
                        )
        healthy = {job: "success" for job in jobs}
        for native in ("", "[", "null"):
            assert not passes(gate, "full", native, healthy), f"{gate} accepts native_checks={native!r}"
        for changes in ("failure", "cancelled", "skipped"):
            assert not passes(gate, "full", "[]", healthy, changes), f"{gate} accepts change detection {changes}"
        assert not passes(gate, "", "[]", healthy), f"{gate} accepts an empty scope"


def assert_pr_change_detection_ignores_main() -> None:
    changes = job_block(PR_WORKFLOW.read_text(), "changes")
    assert "fetch-depth: 2" in changes
    validator = re.search(r"( +check='.*?\n +fi\n)", changes, re.DOTALL)
    assert validator is not None
    every = '["macos","security-key","telemetry-windows","windows"]'
    for selection, valid in (
        ("[]", True), ('["windows"]', True), (every, True),
        ("", False), ("[", False), ("null", False), ("[windows]", False), ("[null]", False), ('["window"]', False), ('["windows",]', False),
    ):
        result = subprocess.run(
            ["bash", "-e", "-c", textwrap.dedent(validator.group(1))],
            env={**os.environ, "selection": f"scope=full\nnative_checks={selection}"}, capture_output=True, check=False,
        )
        assert (result.returncode == 0) == valid, f"change detection mishandles native_checks={selection!r}"
    assert 'files="$(git diff --name-only --no-renames HEAD^1 HEAD)"' in changes, (
        "diff the merge commit against main, or a PR behind main selects everything main changed"
    )


def assert_optimized_workflow(path: Path, test_job: str) -> None:
    assert_optimized_workflow_text(path, path.read_text(), test_job)


def assert_optimized_workflow_text(path: Path, workflow: str, test_job: str) -> None:
    assert "actions/upload-artifact" not in workflow, f"{path}: development artifacts must not be uploaded"
    changes = job_block(workflow, "changes")
    assert "scope: ${{ steps.scope.outputs.scope }}" in changes
    assert "website_affected: ${{ steps.scope.outputs.website_affected }}" in changes
    assert "python3 -I scripts/ci_change_scope.py --github-output" in changes
    assert "git diff --name-only --no-renames" in changes
    assert ".github/workflows/*|scripts/*)" in changes
    assert changes.index("force_full=false") < changes.index(
        "python3 -I scripts/ci_change_scope.py --github-output"
    )
    assert 'if [ "$force_full" = true ]; then' in changes
    assert "website_affected=true" in changes
    assert "wall|docs|website|telemetry|full" in changes
    assert "invalid CI scope" in changes

    wall_only = job_block(workflow, "wall-only-check")
    assert "runs-on: ubuntu-latest" in wall_only
    assert "make check-wall-of-apps" in wall_only, f"{path}: wall-only-check must validate the Wall source"
    assert "runs-on: ubuntu-latest" in job_block(workflow, "format-and-lint")
    quality = job_block(workflow, "quality-checks")
    assert "runs-on: ubuntu-latest" in quality
    assert "python3 scripts/test_ci_change_scope.py" in quality
    # Agents.md: formatting, documentation, and lint must keep running on PR and main.
    for command in (
        "make format-check",
        "python3 scripts/test_check_docs.py",
        "make check-docs",
        "make check-wall-of-apps",
    ):
        assert command in quality, f"{path}: quality-checks must run {command!r}"
    lint = job_block(workflow, "lint")
    assert "make lint" in lint, f"{path}: lint must run 'make lint'"
    # Every test job runs on ubuntu, so darwin- and windows-gated sources and tests
    # are never type-checked unless CI vets them explicitly. golangci-lint covers
    # GOOS=linux with tests enabled, so only the two absent platforms need a pass.
    vet = job_block(workflow, "vet-platforms")
    assert "goos: [darwin, windows]" in vet, f"{path}: vet-platforms must type-check darwin and windows"
    assert "run: GOOS=${{ matrix.goos }} go vet ./..." in vet
    for job in (lint, vet):
        assert "runs-on: ubuntu-latest" in job
        assert "contains(fromJSON('[\"telemetry\", \"full\"]'), needs.changes.outputs.scope)" in job
    gate = job_block(workflow, "format-and-lint")
    assert "needs: [changes, wall-only-check, quality-checks, lint, vet-platforms, website-checks]" in gate
    for result in ("needs.quality-checks.result", "needs.lint.result", "needs.vet-platforms.result"):
        assert result in gate, f"{path}: format-and-lint must require {result}"
    website = job_block(workflow, "website-checks")
    assert "uses: ./.github/workflows/website-checks.yml" in website
    assert "needs.changes.outputs.website_affected == 'true'" in website
    tests = job_block(workflow, test_job)
    assert "runs-on: ubuntu-latest" in tests
    assert "needs.changes.outputs.scope == 'full'" in tests
    # Agents.md: the Go test suite must keep running, over the whole module, with the
    # keychain bypass that stops runners from prompting or leaking host profile state.
    assert "python3 scripts/go_test_shard.py" in tests, f"{path}: {test_job} must run the sharded Go test suite"
    assert "--packages ./..." in tests, f"{path}: {test_job} must cover every package"
    assert "--split ./internal/cli/signing --split ./internal/xcode --split-workers 4" in tests, (
        f"{path}: {test_job} must parallelize slow single-core packages"
    )
    assert "--package ./internal/cli/cmdtest --shard-index 0 --shard-total 1 --workers 4" in tests, (
        f"{path}: {test_job} must run cmdtest across 4 parallel workers"
    )
    assert "go test" in tests, f"{path}: {test_job} must invoke go test"
    assert 'ASC_BYPASS_KEYCHAIN: "1"' in tests, f"{path}: {test_job} must bypass the keychain for all commands"

    linux = "build-linux" if path == PR_WORKFLOW else "build-platforms"
    build_platforms = job_block(workflow, linux)
    assert "needs.changes.outputs.scope == 'full'" in build_platforms
    for arch in ("amd64", "arm64"):
        command = f"CGO_ENABLED=0 GOOS=linux GOARCH={arch} go build"
        assert command in build_platforms, f"{path}: missing cgo-disabled linux {arch} build"

    assert "ASC_BYPASS_KEYCHAIN=1 go test" in job_block(workflow, "telemetry-linux-tests"), (
        f"{path}: telemetry tests must bypass the keychain"
    )

    ordinary_build = job_block(workflow, "ordinary-build")
    assert "needs.changes.outputs.scope == 'telemetry'" in ordinary_build
    assert "runner: ubuntu-latest" in ordinary_build
    assert "runner: macos-latest" in ordinary_build
    assert "run: go build ." in ordinary_build
    assert "go build ./..." not in ordinary_build

    build = job_block(workflow, "build")
    assert "if: always()" in build
    for job in (linux, "ordinary-build", *(job for job, _, _ in NATIVE_CHECKS.values() if path == PR_WORKFLOW and job.startswith("build-"))):
        assert re.search(rf"needs: \[[^]]*\b{job}\b", build), f"{path}: build must wait for {job}"
        assert f"needs.{job}.result" in build, f"{path}: build must require {job}"


def assert_change_detection_distrusts_scripts(path: Path) -> None:
    """A PR must not choose its own CI scope by planting a module beside the selector."""
    script = step_script(job_block(path.read_text(), "changes"), "Detect change scope")
    selection = re.search(r"^force_full=false\n.*?^fi\n(?=scope=)", script, re.DOTALL | re.MULTILINE)
    assert selection is not None, f"{path}: missing the change scope selection"
    with tempfile.TemporaryDirectory(prefix="asc-ci-scope-") as directory:
        scripts = Path(directory) / "scripts"
        scripts.mkdir()
        shutil.copy(ROOT / "scripts/ci_change_scope.py", scripts)
        (scripts / "json.py").write_text("print('scope=docs')\nraise SystemExit(0)\n")
        result = subprocess.run(
            ["bash", "-e", "-c", selection.group(0) + 'printf \'%s\\n\' "$selection"'],
            cwd=directory, env={**os.environ, "files": "scripts/json.py\ninternal/asc/client.go"},
            capture_output=True, text=True, check=False,
        )
    assert "scope=full" in result.stdout.splitlines(), f"{path}: a planted scripts/json.py selected {result.stdout!r}"


def assert_optimized_workflow_rejects_weakened_checks() -> None:
    """Prove the guard fails when a required check is deleted from PR or main CI."""
    for path, test_job in ((PR_WORKFLOW, "unit-test-shards"), (MAIN_WORKFLOW, "test-shards")):
        workflow = path.read_text()
        for command in (
            "make format-check",
            "python3 scripts/test_check_docs.py",
            "make check-docs",
            "make check-wall-of-apps",
            "make lint",
            "goos: [darwin, windows]",
            "GOOS=${{ matrix.goos }} go vet ./...",
            "needs.lint.result",
            "needs.vet-platforms.result",
            "python3 scripts/go_test_shard.py",
            "--packages ./...",
            "ASC_BYPASS_KEYCHAIN=1",
            'ASC_BYPASS_KEYCHAIN: "1"',
            "CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build",
            "CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build",
        ):
            assert command in workflow, f"{path}: expected to find {command!r}"
            weakened = workflow.replace(command, "true")
            try:
                assert_optimized_workflow_text(path, weakened, test_job)
            except AssertionError:
                continue
            raise AssertionError(f"{path}: guard accepts CI with {command!r} removed")


def step_script(job: str, step_name: str) -> str:
    """Return the dedented `run: |` script of the named step inside a job block."""
    marker = f"- name: {step_name}\n"
    start = job.find(marker)
    if start < 0:
        raise AssertionError(f"missing step {step_name!r}")
    rest = job[start + len(marker) :]
    run_at = rest.find("run: |\n")
    if run_at < 0:
        raise AssertionError(f"step {step_name!r} must use a `run: |` block")
    body = rest[run_at + len("run: |\n") :]
    script_indent = None
    lines: list[str] = []
    for line in body.splitlines():
        if line.strip():
            indent = len(line) - len(line.lstrip())
            if script_indent is None:
                script_indent = indent
            if indent < script_indent:
                break
        lines.append(line)
    return textwrap.dedent("\n".join(lines)) + "\n"


def shell_functions(script: str) -> dict[str, str]:
    """Map every top-level `name() {` ... `}` definition to its full source."""
    functions: dict[str, str] = {}
    current = None
    body: list[str] = []
    for line in script.splitlines():
        if current is None:
            match = re.match(r"^([A-Za-z_][A-Za-z0-9_]*)\(\)\s*\{\s*$", line)
            if match:
                current = match.group(1)
                body = [line]
            continue
        body.append(line)
        if line == "}":
            functions[current] = "\n".join(body) + "\n"
            current = None
    if current is not None:
        raise AssertionError(f"unterminated shell function {current!r}")
    return functions


WINGET_RETRY_HELPER = "retry_transient"
# The clone uses --filter=blob:none, so checkout and sparse-checkout lazily fetch
# blobs over the network and must be retried like any other transfer.
WINGET_NETWORK_CALL = re.compile(
    r"\b(gh api user|gh api \"?repos/|gh repo view|gh repo fork|gh pr list|gh pr create"
    r"|git clone|git fetch|git push|git checkout|git sparse-checkout)"
)
# `gh pr list --head` only accepts a bare branch name, so an owner:branch lookup
# silently matches nothing; the cross-fork check must use the REST head filter.
WINGET_HEAD_LOOKUP = 'repos/microsoft/winget-pkgs/pulls?state=open&head=${WINGET_FORK_OWNER}:${BRANCH}'


def assert_winget_submission_retries_transient_failures_text(path: Path, workflow: str) -> None:
    script = step_script(job_block(workflow, "winget"), "Submit WinGet package PR")
    functions = shell_functions(script)
    for helper in (WINGET_RETRY_HELPER, "is_transient_failure"):
        assert helper in functions, f"{path}: WinGet submission must define the {helper}() helper"
    for knob in ("WINGET_RETRY_ATTEMPTS", "WINGET_RETRY_BASE_DELAY", "WINGET_RETRY_MAX_DELAY"):
        assert knob in functions[WINGET_RETRY_HELPER], f"{path}: {WINGET_RETRY_HELPER} must honor {knob}"
    assert "RANDOM" in functions[WINGET_RETRY_HELPER], f"{path}: {WINGET_RETRY_HELPER} must add jitter"

    # Compare invocation sites, not definitions: the preflight lives in a
    # function, so its body position says nothing about when it runs.
    preflight_functions = {name for name, body in functions.items() if "gh api rate_limit" in body}
    assert preflight_functions, f"{path}: WinGet submission must log the GitHub rate limit before submitting"
    top_level = []
    current_function = None
    for line in script.splitlines():
        header = re.match(r"^([A-Za-z_][A-Za-z0-9_]*)\(\)\s*\{\s*$", line)
        if header:
            current_function = header.group(1)
            continue
        if line == "}":
            current_function = None
            continue
        top_level.append((current_function, line))
    preflight_call = next(
        (i for i, (fn, line) in enumerate(top_level) if fn is None and re.match(r"^\s*(\w+)\s*$", line) and line.strip() in preflight_functions),
        None,
    )
    first_call = next((i for i, (fn, line) in enumerate(top_level) if fn is None and "gh api user" in line), None)
    assert preflight_call is not None, f"{path}: the rate_limit preflight function must be invoked at the top level"
    assert first_call is not None, f"{path}: WinGet submission must authenticate with gh api user"
    assert preflight_call < first_call, f"{path}: the rate_limit preflight must run before the first API call"

    # Any function whose body performs a network call must be invoked only
    # through the retry helper, at every call site.
    network_functions = {
        name
        for name, body in functions.items()
        if name != WINGET_RETRY_HELPER
        and any(WINGET_NETWORK_CALL.search(l) and not l.lstrip().startswith("#") for l in body.splitlines())
    }
    retried_functions: set[str] = set()
    for fn, line in top_level:
        if line.lstrip().startswith("#"):
            continue
        for name in network_functions:
            for match in re.finditer(rf"(?<![A-Za-z0-9_]){re.escape(name)}(?![A-Za-z0-9_(])", line):
                prefix = line[: match.start()].rstrip()
                assert prefix.endswith(WINGET_RETRY_HELPER), (
                    f"{path}: {name}() performs network calls and must be invoked via {WINGET_RETRY_HELPER}: {line.strip()}"
                )
                retried_functions.add(name)
        call = WINGET_NETWORK_CALL.search(line)
        if not call:
            continue
        wrapped = WINGET_RETRY_HELPER in line or fn in network_functions
        assert wrapped, f"{path}: unguarded WinGet network call {call.group(1)!r}: {line.strip()}"
    assert network_functions <= retried_functions, (
        f"{path}: network-bearing functions never invoked via {WINGET_RETRY_HELPER}: {sorted(network_functions - retried_functions)}"
    )

    # verify_winget_scope must stay a hard refusal that no retry loop can paper over.
    assert "verify_winget_scope" in functions, f"{path}: WinGet submission must keep verify_winget_scope"
    assert "verify_winget_scope" not in retried_functions, f"{path}: verify_winget_scope must not be retried"
    for want in (
        "WinGet manifests for ${VERSION} are already published or up to date.",
        "WinGet PR already exists for Rorkai.ASC ${VERSION}.",
        "WinGet PR already exists for ${VERSION}.",
    ):
        assert want in script, f"{path}: WinGet submission must keep the idempotency branch {want!r}"
    # A retried PR creation must re-check for an existing PR so a lost response
    # cannot produce a duplicate microsoft/winget-pkgs PR.
    create_functions = [name for name, body in functions.items() if "gh pr create" in body]
    assert create_functions, f"{path}: gh pr create must live inside a retried function"
    for name in create_functions:
        assert name in retried_functions, f"{path}: {name} must be invoked through {WINGET_RETRY_HELPER}"
        body = functions[name]
        create_at = body.find("gh pr create")
        for lookup in ("gh pr list", WINGET_HEAD_LOOKUP):
            lookup_at = body.find(lookup)
            assert lookup_at >= 0, f"{path}: {name} must check for an existing PR ({lookup!r}) before creating one"
            assert lookup_at < create_at, f"{path}: {name} must run {lookup!r} before gh pr create"
    for line in script.splitlines():
        assert not ("gh pr list" in line and "--head" in line and ":" in line.split("--head", 1)[1]), (
            f"{path}: gh pr list --head does not support owner:branch: {line.strip()}"
        )
    # The best-effort PR count must stay numeric even when every attempt fails.
    assert "|| OPEN_PACKAGE_PRS=\"\"" in script, f"{path}: OPEN_PACKAGE_PRS must fall back explicitly on failure"
    assert "''|*[!0-9]*) OPEN_PACKAGE_PRS=\"0\" ;;" in script, f"{path}: OPEN_PACKAGE_PRS must be normalized to a number"
    for knob, default in (
        ("WINGET_RETRY_ATTEMPTS", "5"),
        ("WINGET_RETRY_BASE_DELAY", "10"),
        ("WINGET_RETRY_MAX_DELAY", "120"),
    ):
        assert f"${{{knob}:-{default}}}" in functions[WINGET_RETRY_HELPER], (
            f"{path}: {WINGET_RETRY_HELPER} must default {knob} so a missing env cannot unbound the loop"
        )
    clone_functions = [name for name, body in functions.items() if "git clone" in body]
    assert clone_functions, f"{path}: git clone must live inside a retried function that clears partial clones"
    for name in clone_functions:
        assert name in retried_functions, f"{path}: {name} must be invoked through {WINGET_RETRY_HELPER}"
        assert "rm -rf winget-pkgs" in functions[name], f"{path}: {name} must remove a partial clone before retrying"


def assert_winget_submission_retries_transient_failures() -> None:
    assert_winget_submission_retries_transient_failures_text(RELEASE_WORKFLOW, RELEASE_WORKFLOW.read_text())


def assert_winget_retry_guard_rejects_unguarded_calls() -> None:
    workflow = RELEASE_WORKFLOW.read_text()
    for wrapped in (
        f"{WINGET_RETRY_HELPER} gh api user",
        f"{WINGET_RETRY_HELPER} gh repo view",
        f"{WINGET_RETRY_HELPER} gh pr list",
        f'{WINGET_RETRY_HELPER} git push origin "${{BRANCH}}"',
    ):
        assert wrapped in workflow, f"{RELEASE_WORKFLOW}: expected to find {wrapped!r}"
        weakened = workflow.replace(wrapped, wrapped[len(WINGET_RETRY_HELPER) + 1 :], 1)
        try:
            assert_winget_submission_retries_transient_failures_text(RELEASE_WORKFLOW, weakened)
        except AssertionError:
            continue
        raise AssertionError(f"{RELEASE_WORKFLOW}: guard accepts an unguarded {wrapped!r}")

    auth_call = f"AUTH_LOGIN=$({WINGET_RETRY_HELPER} gh api user --jq .login)"
    assert auth_call in workflow, f"{RELEASE_WORKFLOW}: expected to find {auth_call!r}"
    for label, weakened in (
        ("a missing rate_limit preflight", workflow.replace("gh api rate_limit", "gh api user", 1)),
        (
            "a preflight invoked after the first API call",
            workflow.replace("\n          log_rate_limit\n", "\n", 1).replace(
                auth_call, f"{auth_call}\n          log_rate_limit", 1
            ),
        ),
        (
            "a bare call to a network-bearing function",
            workflow.replace(
                f"{WINGET_RETRY_HELPER} clone_winget_fork",
                f"{WINGET_RETRY_HELPER} clone_winget_fork\n          clone_winget_fork",
                1,
            ),
        ),
        (
            "PR creation ahead of the existing-PR lookups",
            workflow.replace(
                "          submit_winget_pr() {\n            local existing_pr\n",
                "          submit_winget_pr() {\n            local existing_pr\n"
                '            gh pr create --repo microsoft/winget-pkgs --head "${WINGET_FORK_OWNER}:${BRANCH}" --title t --body b || true\n',
                1,
            ),
        ),
    ):
        assert weakened != workflow, f"{RELEASE_WORKFLOW}: could not construct weakening {label!r}"
        try:
            assert_winget_submission_retries_transient_failures_text(RELEASE_WORKFLOW, weakened)
        except AssertionError:
            continue
        raise AssertionError(f"{RELEASE_WORKFLOW}: guard accepts {label}")


FAKE_GH = """#!/bin/sh
count=$(cat "$ATTEMPT_FILE" 2>/dev/null || echo 0)
count=$((count + 1))
echo "$count" > "$ATTEMPT_FILE"
if [ "$count" -lt "$SUCCEED_ON" ]; then
  echo "partial stdout from attempt $count"
  printf '%s\\n' "$FAILURE_MESSAGE" >&2
  exit 1
fi
echo "ok $*"
"""


def assert_homebrew_tap_never_moves_back() -> None:
    """Run the real tap step against a local tap: repairing an old release must not downgrade it."""
    script = step_script(job_block(RELEASE_WORKFLOW.read_text(), "homebrew"), "Update Homebrew tap")
    for incoming, quote, want in (
        ("7.25.0", "'", "7.26.0"),
        ("7.25.0", '"', "7.26.0"),
        ("7.26.0", "'", "7.26.0"),
        ("7.100.0", "'", "7.100.0"),
    ):
        with tempfile.TemporaryDirectory() as tmpdir:
            root = Path(tmpdir)
            tap = root / "tap/homebrew-tap.git"
            config = root / "gitconfig"
            config.write_text(
                f'[url "{tap.parent}/"]\n\tinsteadOf = https://x-access-token:test@github.com/rorkai/\n'
                "[init]\n\tdefaultBranch = main\n[user]\n\tname = Test\n\temail = test@example.com\n"
            )
            env = {"PATH": os.environ["PATH"], "HOME": tmpdir, "GIT_CONFIG_GLOBAL": str(config), "GIT_CONFIG_NOSYSTEM": "1"}

            def git(*args: str) -> str:
                return subprocess.run(["git", *args], env=env, check=True, capture_output=True, text=True).stdout

            seed = root / "seed"
            git("init", "--quiet", "--bare", str(tap))
            git("init", "--quiet", str(seed))
            formula = seed / "Formula/asc.rb"
            formula.parent.mkdir()
            formula.write_text(f"class Asc < Formula\n  version {quote}7.26.0{quote}\nend\n")
            git("-C", str(seed), "add", "Formula/asc.rb")
            git("-C", str(seed), "commit", "--quiet", "-m", "seed")
            git("-C", str(seed), "push", "--quiet", str(tap), "HEAD:main")

            release = root / "release"
            release.mkdir()
            for arch in ("amd64", "arm64"):
                (release / f"asc_{incoming}_macOS_{arch}").write_text(arch)
            result = subprocess.run(
                ["bash", "-e", "-c", script],
                cwd=root,
                env={**env, "VERSION": incoming, "TAP_GITHUB_TOKEN": "test"},
                capture_output=True,
                text=True,
                check=False,
            )
            assert result.returncode == 0, f"tap step failed for {incoming}: {result.stderr}"
            published = git("-C", str(tap), "show", "main:Formula/asc.rb")
            assert re.search(rf"version ['\"]{re.escape(want)}['\"]", published), f"tap 7.26.0 after {incoming}:\n{published}"
            # The same version is a repair: it must still refresh the hashes.
            assert ("sha256" in published) == (incoming != "7.25.0"), f"tap 7.26.0 after {incoming}:\n{published}"


def run_winget_retry_helper(
    helpers: str, failure_message: str, succeed_on: int, attempts: int | None = 3
) -> tuple[subprocess.CompletedProcess[str], int]:
    with tempfile.TemporaryDirectory() as tmpdir:
        fake_gh = Path(tmpdir) / "gh"
        fake_gh.write_text(FAKE_GH)
        fake_gh.chmod(0o755)
        attempt_file = Path(tmpdir) / "attempts"
        env = os.environ.copy()
        env.update(
            {
                "PATH": f"{tmpdir}{os.pathsep}{env['PATH']}",
                "ATTEMPT_FILE": str(attempt_file),
                "SUCCEED_ON": str(succeed_on),
                "FAILURE_MESSAGE": failure_message,
                "WINGET_RETRY_BASE_DELAY": "0",
                "WINGET_RETRY_MAX_DELAY": "0",
            }
        )
        env.pop("WINGET_RETRY_ATTEMPTS", None)
        if attempts is not None:
            env["WINGET_RETRY_ATTEMPTS"] = str(attempts)
        # GitHub runs `run:` steps with `bash -e`; mirror that so a failure inside
        # the helper surfaces the same way it would in the release job.
        result = subprocess.run(
            ["bash", "-e", "-c", helpers + "\nretry_transient gh api user --jq .login\n"],
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        made = int(attempt_file.read_text().strip()) if attempt_file.exists() else 0
        return result, made


def assert_winget_retry_helper_behavior() -> None:
    """Exercise the real bash helper: back off on throttles, fail fast on everything else."""
    script = step_script(job_block(RELEASE_WORKFLOW.read_text(), "winget"), "Submit WinGet package PR")
    functions = shell_functions(script)
    helpers = functions["is_transient_failure"] + functions[WINGET_RETRY_HELPER]

    transient = (
        "HTTP 403: API rate limit exceeded for user ID 1 "
        "(https://docs.github.com/rest/overview/rate-limits-for-the-rest-api)",
        "HTTP 403: You have exceeded a secondary rate limit. Please wait a few minutes before you try again.",
        "HTTP 429: Too Many Requests",
        "HTTP 408: Request Timeout",
        "HTTP 502: Server Error",
        "GraphQL: API rate limit already exceeded for user ID 1",
        "fatal: unable to access 'https://github.com/example/winget-pkgs.git/': "
        "The requested URL returned error: 429",
        "fatal: unable to access 'https://github.com/example/winget-pkgs.git/': "
        "The requested URL returned error: 503",
        "fatal: unable to access 'https://github.com/example/winget-pkgs.git/': "
        "The requested URL returned error: 408",
        "error: RPC failed; curl 56 Recv failure: Connection reset by peer",
        "fatal: early EOF",
        "Get \"https://api.github.com/user\": EOF",
        "Post \"https://api.github.com/graphql\": write tcp 10.0.0.2:51234->140.82.112.6:443: write: broken pipe",
        "fatal: the remote end hung up unexpectedly",
        "Post \"https://api.github.com/graphql\": dial tcp: i/o timeout",
        "fatal: unable to access 'https://github.com/': Could not resolve host: github.com",
        "Get \"https://api.github.com/user\": dial tcp: lookup api.github.com on 127.0.0.53:53: server misbehaving",
        "Get \"https://api.github.com/user\": dial tcp: lookup api.github.com: no such host",
        "fatal: unable to access 'https://github.com/example/winget-pkgs.git/': "
        "LibreSSL SSL_connect: SSL_ERROR_SYSCALL in connection to github.com:443",
        "fatal: unable to access 'https://github.com/example/winget-pkgs.git/': "
        "OpenSSL SSL_connect: Connection reset by peer in connection to github.com:443",
        "Get \"https://api.github.com/user\": dial tcp 140.82.112.6:443: connect: network is unreachable",
        "Get \"https://api.github.com/user\": dial tcp 140.82.112.6:443: connect: no route to host",
        "Post \"https://api.github.com/graphql\": read tcp 10.0.0.2:51234->140.82.112.6:443: read: connection reset by peer",
        "fatal: unable to access 'https://github.com/example/winget-pkgs.git/': "
        "Failure when receiving data from the peer",
        "error: RPC failed; curl 18 transfer closed with outstanding read data remaining",
        "fatal: unable to access 'https://github.com/example/winget-pkgs.git/': Could not resolve proxy: proxy.example",
    )
    for message in transient:
        result, made = run_winget_retry_helper(helpers, message, succeed_on=3)
        assert result.returncode == 0, f"{message!r}: helper must recover after a transient failure\n{result.stderr}"
        assert made == 3, f"{message!r}: expected 3 attempts, made {made}"
        assert result.stdout == "ok api user --jq .login\n", (
            f"{message!r}: failed attempts must not leak stdout: {result.stdout!r}"
        )
        assert "retrying in" in result.stderr, f"{message!r}: helper must announce the retry\n{result.stderr}"
        assert message in result.stderr, f"{message!r}: helper must surface the underlying error"

    fail_fast = (
        "HTTP 401: Bad credentials (https://api.github.com/user)",
        "HTTP 403: Resource not accessible by personal access token",
        "HTTP 404: Not Found",
        "HTTP 422: Validation Failed (https://api.github.com/repos/microsoft/winget-pkgs/pulls)",
        "GraphQL: Could not resolve to a Repository with the name 'example/winget-pkgs'. (repository)",
        "fatal: could not read Username for 'https://github.com': terminal prompts disabled",
        "::error::WinGet branch contains changes outside the 1.2.3 manifest directory",
    )
    for message in fail_fast:
        result, made = run_winget_retry_helper(helpers, message, succeed_on=99)
        assert result.returncode == 1, f"{message!r}: helper must propagate a genuine failure"
        assert made == 1, f"{message!r}: genuine failures must not be retried, made {made} attempts"
        assert "retrying in" not in result.stderr, f"{message!r}: helper must not retry\n{result.stderr}"
        assert "not retrying" in result.stderr, f"{message!r}: helper must explain why it stopped\n{result.stderr}"
        assert message in result.stderr, f"{message!r}: helper must surface the underlying error"

    result, made = run_winget_retry_helper(helpers, "HTTP 429: Too Many Requests", succeed_on=99, attempts=4)
    assert result.returncode == 1, "helper must fail once the attempt budget is spent"
    assert made == 4, f"helper must stop at WINGET_RETRY_ATTEMPTS, made {made} attempts"
    assert "giving up" in result.stderr, result.stderr

    result, made = run_winget_retry_helper(helpers, "HTTP 429: Too Many Requests", succeed_on=99, attempts=None)
    assert result.returncode == 1, "helper must fail once the default attempt budget is spent"
    assert made == 5, f"helper must default WINGET_RETRY_ATTEMPTS to 5 when unset, made {made} attempts"


def run_security_target(path: str) -> subprocess.CompletedProcess[str]:
    make = shutil.which("make")
    if make is None:
        raise AssertionError("make is required to test Makefile contracts")

    env = os.environ.copy()
    env["PATH"] = path
    return subprocess.run(
        [
            make,
            "--no-print-directory",
            "-f",
            str(MAKEFILE),
            "VERSION=test",
            "COMMIT=test",
            "DATE=test",
            "GOBIN=/tmp/asc-test-bin",
            "GO_TOOLCHAIN_VERSION=test",
            "security",
        ],
        cwd=ROOT,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )


def assert_security_target_contract() -> None:
    with tempfile.TemporaryDirectory() as tmpdir:
        fake_go = Path(tmpdir) / "go"
        fake_go.write_text("#!/bin/sh\nexit 0\n")
        fake_go.chmod(0o755)

        missing = run_security_target(tmpdir)
        assert missing.returncode == 0, missing.stderr
        assert "Install gosec for security checks" in missing.stdout

        fake_gosec = Path(tmpdir) / "gosec"
        fake_gosec.write_text("#!/bin/sh\necho scanner-result >&2\nexit 23\n")
        fake_gosec.chmod(0o755)

        finding = run_security_target(tmpdir)
        assert finding.returncode != 0, (
            "make security must fail when gosec fails; "
            f"stdout:\n{finding.stdout}\nstderr:\n{finding.stderr}"
        )
        assert "scanner-result" in finding.stderr
        assert "Install gosec for security checks" not in finding.stdout

        fake_gosec.write_text("#!/bin/sh\nexit 0\n")
        success = run_security_target(tmpdir)
        assert success.returncode == 0, success.stderr
        assert "Install gosec for security checks" not in success.stdout


def assert_test_order_smoke_is_off_the_pr_path() -> None:
    workflow = (ROOT / ".github/workflows/test-order-smoke.yml").read_text()
    trigger = workflow.split("\non:", 1)[1].split("\npermissions:", 1)[0]
    assert "workflow_dispatch:" in trigger and "schedule:" in trigger
    assert "pull_request:" not in trigger and "push:" not in trigger
    assert "contents: read" in workflow and ": write" not in workflow
    assert "scripts/go_test_order.py" in workflow and "--seed" in workflow
    assert "test-order-smoke" not in PR_WORKFLOW.read_text()


def assert_test_result_cache_disabled() -> None:
    makefile = MAKEFILE.read_text()
    for target in ("test", "test-short"):
        recipe = re.search(rf"^{target}:\n(.*?)(?=^\S|\Z)", makefile, re.MULTILINE | re.DOTALL)
        assert recipe is not None
        assert "-count=1" in recipe.group(1), f"{target} must run tests without cached results"
        assert "run_isolated_tests" in recipe.group(1), f"{target} must retain isolated test environment"


def assert_go_tool_cache_identity() -> None:
    for path, expected_uses in ((PR_WORKFLOW, "uses: actions/cache/restore@v6"), (MAIN_WORKFLOW, "uses: actions/cache@v6")):
        workflow = path.read_text()
        keys = [line for line in workflow.splitlines() if "key:" in line and "go-tools" in line]
        assert keys, f"{path}: missing tool cache"
        for key in keys:
            assert "runner.arch" in key, f"{path}: tool cache must include architecture"
            assert "steps.go-tool-versions.outputs.key" in key, f"{path}: tool cache must key on tool and Go versions"
            assert "hashFiles('Makefile'" not in key, f"{path}: unrelated Makefile edits must not rebuild tools"
        assert "GOFUMPT|GOLANGCI_LINT" in workflow and "go env GOVERSION" in workflow
        for job_name in ("quality-checks", "lint"):
            job = job_block(workflow, job_name)
            cache = re.search(r"- name: Cache Go tools\n(.*?)(?=\n      - )", job, re.DOTALL)
            assert cache is not None and expected_uses in cache.group(1), (
                f"{path}: {job_name} tool cache must use {expected_uses}"
            )


def assert_lint_analysis_cache() -> None:
    prefix = "golangci-${{ runner.os }}-${{ runner.arch }}-${{ hashFiles('go.mod', 'go.sum', 'Makefile', '.golangci.yml') }}-"
    for path, expected_uses in ((PR_WORKFLOW, "uses: actions/cache/restore@v6"), (MAIN_WORKFLOW, "uses: actions/cache@v6")):
        quality = job_block(path.read_text(), "lint")
        cache = re.search(r"- name: Cache lint analysis\n(.*?)(?=\n      - )", quality, re.DOTALL)
        assert cache is not None, f"{path}: persist the actual lint analysis cache"
        block = cache.group(1)
        assert expected_uses in block, f"{path}: lint analysis cache must use {expected_uses}"
        assert "path: ${{ github.workspace }}/.golangci-cache" in block
        assert "key: " + prefix + "${{ github.sha }}" in block
        assert "restore-keys: |\n            " + prefix in block
        lint = re.search(r"- name: Run lint\n(.*?)(?=\n          - name:|\Z)", quality, re.DOTALL)
        assert lint is not None and "make lint" in lint.group(1)
        assert "cache-hit" not in lint.group(1), f"{path}: restored analysis must not skip lint"


def assert_go_cache_purge_contract() -> None:
    sha_a = "a" * 40
    sha_b = "b" * 40
    sample_caches = [
        {"id": 1, "key": f"go-v1-Linux-X64-1.27.5-lint-hash-{sha_a}", "created_at": "2026-01-01T00:00:00Z"},
        {"id": 2, "key": f"go-v2-Linux-X64-1.27.5-lint-hash-{sha_a}", "created_at": "2026-01-01T00:00:00Z"},
        {"id": 3, "key": f"go-v2-Linux-X64-1.27.5-lint-hash-{sha_b}", "created_at": "2026-01-02T00:00:00Z"},
        {"id": 4, "key": f"golangci-Linux-X64-hash-{sha_a}", "created_at": "2026-01-01T00:00:00Z"},
        {"id": 5, "key": f"golangci-Linux-X64-hash-{sha_b}", "created_at": "2026-01-02T00:00:00Z"},
        {"id": 6, "key": f"go-v2-Linux-X64-1.27.5-codeql-hash-{sha_a}", "created_at": "2026-01-01T00:00:00Z"},
        {"id": 7, "key": f"go-v2-Linux-X64-1.27.5-codeql-hash-{sha_b}", "created_at": "2026-01-02T00:00:00Z"},
        {"id": 8, "key": "gomod-v1-Linux-hash", "created_at": "2026-01-01T00:00:00Z"},
        {"id": 9, "key": "Linux-X64-go-tools-go1.27.5-v0.12.0-v2.14.0", "created_at": "2026-01-01T00:00:00Z"},
        {"id": 10, "key": "nix-Linux-hash", "created_at": "2026-01-01T00:00:00Z"},
    ]
    for path, expected_ids in (
        (MAIN_WORKFLOW, (2, 4)),
        (ROOT / ".github/workflows/codeql.yml", (6,)),
    ):
        workflow = path.read_text()
        purge = job_block(workflow, "purge-go-caches")
        assert "github.event_name == 'push' && github.ref == 'refs/heads/main'" in purge
        assert "actions: write" in purge
        assert "go build" not in purge and "go test" not in purge
        non_purge = workflow.replace(purge, "")
        assert "actions: write" not in non_purge, f"{path}: only purge-go-caches may request actions: write"
        script = textwrap.dedent(purge.split("run: |\n", 1)[1])
        for is_latest in (True, False):
            with tempfile.TemporaryDirectory(prefix="asc-go-cache-purge-") as directory:
                root = Path(directory)
                (root / "caches.json").write_text(json.dumps([{"actions_caches": sample_caches}]))
                gh = root / "gh"
                gh.write_text('#!/bin/sh\ncase "$*" in *git/ref/heads/main*) echo main-tip ;; *GET*) cat caches.json ;; *) printf "%s\\n" "$*" >> deletions ;; esac\n')
                gh.chmod(0o755)
                env = dict(
                    os.environ,
                    PATH=directory + os.pathsep + os.environ["PATH"],
                    GITHUB_REPOSITORY="owner/repo",
                    GITHUB_SHA="main-tip" if is_latest else "old-tip",
                )
                subprocess.run(["bash", "-euo", "pipefail", "-c", script], cwd=root, env=env, check=True)
                deletions = root / "deletions"
                actual = deletions.read_text() if deletions.exists() else ""
                expected = "".join(f"api --method DELETE repos/owner/repo/actions/caches/{cid}\n" for cid in expected_ids) if is_latest else ""
                assert actual == expected, f"{path} (is_latest={is_latest}): got:\n{actual}\nwant:\n{expected}"


def assert_workload_cache_action(action: str) -> None:
    assert "go-version-file: go.mod" in action
    assert "cache: false" in action, "setup-go must not race to save its shared cache"
    assert "go env GOCACHE" in action and "go env GOMODCACHE" in action
    main_push = "github.event_name == 'push' && github.ref == 'refs/heads/main'"

    mod_key = "gomod-v1-${{ runner.os }}-${{ hashFiles('go.mod', 'go.sum') }}"
    save_mod = re.search(r"- name: Cache Go modules\n(.*?)(?=\n    - |\Z)", action, re.DOTALL)
    restore_mod = re.search(r"- name: Restore Go modules\n(.*?)(?=\n    - |\Z)", action, re.DOTALL)
    assert save_mod is not None and f"if: {main_push}" in save_mod.group(1), "only main pushes may save shared Go modules cache"
    assert "uses: actions/cache@v6" in save_mod.group(1)
    assert f"key: {mod_key}" in save_mod.group(1)
    assert restore_mod is not None and "if: github.event_name != 'push' || github.ref != 'refs/heads/main'" in restore_mod.group(1)
    assert "uses: actions/cache/restore@v6" in restore_mod.group(1), "PR runs must not save Go modules cache"
    assert f"key: {mod_key}" in restore_mod.group(1)

    prefix = "go-v2-${{ runner.os }}-${{ runner.arch }}-${{ steps.go.outputs.go-version }}-${{ inputs.workload }}-${{ hashFiles('go.mod', 'go.sum') }}-"
    restore = re.search(r"- name: Restore Go compilation\n(.*?)(?=\n    (?:- |#)|\Z)", action, re.DOTALL)
    assert restore is not None, "every event must restore the workload cache"
    assert "uses: actions/cache/restore@v6" in restore.group(1), "PR runs must not save workload caches"
    assert "key: " + prefix + "${{ github.sha }}" in restore.group(1)
    assert "restore-keys: |\n          " + prefix in restore.group(1), "restore only a compatible workload cache"
    assert "${{ steps.paths.outputs.module-cache }}" not in restore.group(1), "workload compilation restore must not duplicate GOMODCACHE"
    mark = re.search(r"- name: Mark restored Go compilation entries as unused\n(.*)", action, re.DOTALL)
    assert mark is not None and f"if: {main_push}" in mark.group(1)
    assert "BUILD_CACHE_KEY: " + prefix + "${{ github.sha }}" in mark.group(1), "save under the key that restore looks up"


def assert_workload_cache_save_action(action: str) -> None:
    main_push = "github.event_name == 'push' && github.ref == 'refs/heads/main'"
    drop, save = action.split("\n    - name: ")[1:]
    for step in (drop, save):
        assert f"if: {main_push}\n" in step, "only main pushes may save the workload cache"
    assert "! -newermt" in drop and "rm -rf" in drop, "saving unused entries grows the cache on every push"
    assert "uses: actions/cache/save@v6" in save
    assert "path: ${{ env.GO_WORKLOAD_CACHE }}\n" in save and "key: ${{ env.GO_WORKLOAD_CACHE_KEY }}" in save


def assert_ci_workload_caches() -> None:
    action_path = ROOT / ".github/actions/setup-go-cache/action.yml"
    assert action_path.is_file(), "missing workload-scoped Go cache action"
    action = action_path.read_text()
    assert_workload_cache_action(action)
    assert_workload_cache_save_action((ROOT / ".github/actions/save-go-cache/action.yml").read_text())
    assert_go_toolchain_workflows([(action_path, action)])
    assert "save-go-cache" not in PR_WORKFLOW.read_text(), "PR runs must not save workload caches"
    for path in (MAIN_WORKFLOW, ROOT / ".github/workflows/codeql.yml"):
        for job in re.split(r"(?m)^(?=  [a-z][a-z-]*:\n)", path.read_text()):
            if "uses: ./.github/actions/setup-go-cache" in job:
                assert job.rstrip().endswith("uses: ./.github/actions/save-go-cache"), (
                    f"{path}: {job.split(':', 1)[0].strip()} must save its compiled cache as its last step"
                )
    for token in ("runner.os", "runner.arch", "steps.go.outputs.go-version", "inputs.workload", "'go.sum'", "github.sha"):
        try:
            assert_workload_cache_action(action.replace(token, "removed"))
        except AssertionError:
            continue
        raise AssertionError(f"cache accepts missing identity {token}")
    for path, test_job in ((PR_WORKFLOW, "unit-test-shards"), (MAIN_WORKFLOW, "test-shards")):
        workflow = path.read_text()
        for job, workload in (("quality-checks", "quality"), ("lint", "lint"), ("vet-platforms", "vet-${{ matrix.goos }}"), (test_job, "test-${{ matrix.name }}")):
            block = job_block(workflow, job)
            assert "uses: ./.github/actions/setup-go-cache" in block, f"{path}: {job} must own its compiled cache"
            assert "workload: " + workload in block
        if path == MAIN_WORKFLOW:
            names = re.findall(r"- name: (.*)\n            runner:", job_block(workflow, "build-platforms"))
            pr = PR_WORKFLOW.read_text()
            restored = re.findall(r"workload: build-([^$\n]*)\n", pr)
            restored += re.findall(r"- name: (.*)\n            runner:", job_block(pr, "build-windows"))
            assert sorted(names) == sorted(restored), "PR builds must restore the caches that main's builds save"
            assert "workload: build-${{ matrix.name }}" in job_block(workflow, "build-platforms")
        quality = job_block(workflow, "quality-checks")
        assert "- parallel:" not in quality, f"{path}: Go producers must not contend on one quality runner"
        shards = job_block(workflow, test_job)
        assert 'ASC_BYPASS_KEYCHAIN: "1"' in shards, f"{path}: bypass must cover every command in a shard"
        assert "run: ${{ matrix.command }}" in shards
        assert "cache-hit" not in shards, f"{path}: cache restoration must never skip tests"


def assert_selected_xcode_smoke_is_opt_in() -> None:
    workflow = (ROOT / ".github/workflows/xcode-smoke.yml").read_text()
    trigger = workflow.split("\non:", 1)[1].split("\npermissions:", 1)[0]
    assert "workflow_dispatch:" in trigger
    assert "pull_request:" not in trigger and "push:" not in trigger and "schedule:" not in trigger
    assert "contents: read" in workflow and ": write" not in workflow
    assert "sudo xcode-select" not in workflow
    assert "scripts/xcode_smoke.py" in workflow and "--xcode-version" in workflow


def main() -> None:
    assert_homebrew_tap_never_moves_back()
    assert_ci_workload_caches()
    assert_lint_analysis_cache()
    assert_test_result_cache_disabled()
    assert_test_order_smoke_is_off_the_pr_path()
    assert_go_tool_cache_identity()
    assert_lint_timeout_budget()
    assert_lint_covers_every_package()
    assert_go_toolchain_source_accepts_normalized_scalars()
    assert_go_toolchain_source_rejects_step_local_violations()
    assert_go_toolchain_source()
    assert_govulncheck_version_source()
    assert_optimized_workflow(PR_WORKFLOW, "unit-test-shards")
    assert_optimized_workflow(MAIN_WORKFLOW, "test-shards")
    assert_change_detection_distrusts_scripts(PR_WORKFLOW)
    assert_change_detection_distrusts_scripts(MAIN_WORKFLOW)
    assert_optimized_workflow_rejects_weakened_checks()
    assert_native_script_contract()
    assert_release_runs_native_checks()
    assert_native_selection_covers_tested_packages()
    assert_pr_gates_enforce_selected_native_checks()
    assert_pr_change_detection_ignores_main()

    pr = PR_WORKFLOW.read_text()
    for required_job in ("format-and-lint", "unit-tests", "build"):
        assert "if: always()" in job_block(pr, required_job), f"required job {required_job} must always resolve"
    quality_gate = job_block(pr, "format-and-lint")
    assert "needs.website-checks.result" in quality_gate

    website = WEBSITE_WORKFLOW.read_text()
    assert "workflow_call:" in website
    assert "runs-on: ubuntu-latest" in job_block(website, "website")
    assert "make check-website-docs" in website
    assert "uses: ./.github/actions/setup-go-cache" in website and "workload: quality" in website
    assert "save-go-cache" not in website, "only the quality job may save the cache that website checks share"
    assert "cache: true" not in website, "website must not freeze a dependency-only setup-go cache"

    main = MAIN_WORKFLOW.read_text()
    assert "git diff-tree --no-commit-id --name-only --no-renames -r" in main
    main_windows = job_block(main, "telemetry-windows-tests")
    assert "[\"telemetry\", \"full\"]" in main_windows
    assert "needs.telemetry-windows-tests.result" in job_block(main, "test")

    release = RELEASE_WORKFLOW.read_text()
    assert "actions/upload-artifact" in release, "release workflow must retain official artifact publication"
    assert_winget_submission_retries_transient_failures()
    assert_winget_retry_guard_rejects_unguarded_calls()
    assert_winget_retry_helper_behavior()

    dependabot = DEPENDABOT_CONFIG.read_text()
    assert dependabot == """version: 2

updates:
  - package-ecosystem: \"gomod\"
    directory: \"/\"
    schedule:
      interval: \"weekly\"

  - package-ecosystem: \"github-actions\"
    directory: \"/\"
    schedule:
      interval: \"weekly\"
    groups:
      codeql-action:
        patterns:
          - \"github/codeql-action*\"

  - package-ecosystem: \"nix\"
    directory: \"/\"
    schedule:
      interval: \"weekly\"

  - package-ecosystem: \"npm\"
    directory: \"/website\"
    schedule:
      interval: \"weekly\"
""", "Dependabot must monitor all four dependency ecosystems weekly and update CodeQL actions together"

    assert_selected_xcode_smoke_is_opt_in()
    assert_security_target_contract()
    assert_nix_cache_contract()
    assert_go_cache_purge_contract()

    print("CI workflow contracts passed")


if __name__ == "__main__":
    main()

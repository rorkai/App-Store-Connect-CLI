#!/usr/bin/env python3
"""Classify changed paths for conservative CI test selection."""

from __future__ import annotations

import argparse
import json
import re
import sys
from collections.abc import Iterable
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent

WALL_SOURCE = "docs/wall-of-apps.json"
OPENAPI_SNAPSHOTS = {"docs/openapi/latest.json", "docs/openapi/web/latest.json"}
EMBEDDED_GUIDES = {"docs/API_NOTES.md", "docs/WORKFLOWS.md", "docs/THIRD_PARTY_NOTICES.md"}
WEBSITE_PREFIX = "website/"
TELEMETRY_PREFIX = "internal/telemetry/"
TELEMETRY_CLI_PREFIX = "internal/cli/telemetry/"

# Checks that need a macOS or Windows runner, and the packages or files that
# select each one on a PR: those it tests and everything beneath them. Main and the release
# run every check whatever changed, and PRs always vet the darwin and windows
# sources on Linux. scripts/test_ci_workflows.py compares these lists with Go's
# dependency graph, so a new dependency must be added here.
NATIVE_FOUNDATIONS = {
    "internal/artifacts",
    "internal/ascterritory",
    "internal/auth",
    "internal/boundedio",
    "internal/config",
    "internal/credentialenv",
    "internal/deviceset",
    "internal/diagnosticoutput",
    "internal/distribution",
    "internal/infoplist",
    "internal/inputerror",
    "internal/keychainprompt",
    "internal/lazyregexp",
    "internal/pppindex",
    "internal/ratebudget",
    "internal/readonly",
    "internal/rootfs",
    "internal/screenshotcatalog",
    "internal/secureopen",
    "internal/testguard",
    "internal/urlsanitize",
}
NATIVE_CHECK_PACKAGES = {
    "macos": NATIVE_FOUNDATIONS | {
        "internal/appleauth",
        "internal/cli/certificates",
        "internal/cli/notarization",
        # Certificate exports set their macOS ACL through this writer.
        "internal/cli/shared/safe_write.go",
        "internal/cli/signing",
        "internal/iosbuild",
        "internal/screenshots",
        "internal/securitykey",
        "internal/signing",
        "internal/xcode",
    },
    "security-key": NATIVE_FOUNDATIONS | {
        "internal/appleauth",
        "internal/asctest",
        "internal/cli/web",
        "internal/handlertest",
        "internal/metadataurl",
        "internal/securitykey",
        "internal/web",
        "internal/xcode",
    },
    "telemetry-windows": NATIVE_FOUNDATIONS | {
        "internal/telemetry",
    },
    "windows": NATIVE_FOUNDATIONS | {
        # The credential smoke runs the built CLI, which Go's dependency graph
        # of the test does not show.
        "cmd",
        "internal/appleauth",
        "internal/asctest",
        "internal/cli/auth",
        "internal/cli/certificates",
        "internal/cli/registry",
        "internal/cli/shared",
        "internal/cli/xcode",
        "internal/handlertest",
        "internal/screenshots",
        "internal/securitykey",
        "internal/workflow",
        "internal/xcode",
    },
}
# Dependencies of the native tests that do not select them. These change in
# every other PR and hold almost no platform code; a file that does hold some
# selects the macOS and Windows checks by its own content.
NATIVE_NEUTRAL_PACKAGES = {
    "internal/asc",
    "internal/cli/pricing",
    "internal/cli/sandbox",
    "internal/cli/schema",
    "internal/cli/shared",
    "internal/cli/submit",
    "internal/cli/validate",
    "internal/validation",
    "internal/web",
}
PLATFORM_SOURCE = re.compile(
    r"^//go:build .*\b(?:amd64|arm64|cgo|darwin|linux|unix|windows)\b|\bruntime\.(?:GOOS|GOARCH)\b", re.MULTILINE
)
PLATFORM_SUFFIX = re.compile(r"_(?:darwin|linux|windows|amd64|arm64)(?:_(?:amd64|arm64))?(?:_test)?\.go$")
SECURITY_KEY_SOURCE = re.compile(r"^//go:build .*\bfido2\b", re.MULTILINE)
CGO_IMPORT = re.compile(r'^\s*(?:import\s+)?"C"(?:\s|$)', re.MULTILINE)
# Go compiles these into a package without any Go file naming them.
COMPILED_SUFFIXES = (".c", ".cc", ".cpp", ".cxx", ".m", ".h", ".hh", ".hpp", ".hxx", ".s", ".S", ".sx", ".syso")


def path_kind(path: str) -> str:
    if path == WALL_SOURCE:
        return "wall"
    if path in OPENAPI_SNAPSHOTS or path in EMBEDDED_GUIDES:
        return "full"
    if path.startswith(TELEMETRY_CLI_PREFIX):
        return "full"
    if path.startswith(TELEMETRY_PREFIX):
        return "telemetry"
    if path.endswith(".go"):
        return "full"
    if path.startswith(WEBSITE_PREFIX):
        return "website"
    if path.startswith("docs/"):
        return "docs"
    if path.startswith(".agents/skills/") and (
        path.endswith(".md") or path.endswith("/agents/openai.yaml")
    ):
        return "docs"
    if "/" not in path and path.endswith(".md"):
        return "docs"
    return "full"


def classify(paths: Iterable[str]) -> str:
    normalized = [path.strip() for path in paths if path.strip()]
    if not normalized:
        return "full"
    if normalized == [WALL_SOURCE]:
        return "wall"

    kinds = {path_kind(path) for path in normalized}
    if "wall" in kinds or "full" in kinds:
        return "full"

    if kinds == {"telemetry"}:
        return "telemetry"
    if kinds == {"website"}:
        return "website"
    if kinds <= {"docs", "website"}:
        return "docs"
    return "full"


def affects_website(paths: Iterable[str]) -> bool:
    return any(path_kind(path.strip()) == "website" for path in paths if path.strip())


def within(path: str, packages: Iterable[str]) -> bool:
    return any(path == package or path.startswith(package + "/") for package in packages)


def native_checks(paths: Iterable[str], root: Path = REPO_ROOT) -> list[str]:
    """Select the native checks a change can affect, and all of them when unsure."""
    every = set(NATIVE_CHECK_PACKAGES)
    selected: set[str] = set()
    directories: set[Path] = set()
    normalized = [path.strip() for path in paths if path.strip()]
    if not normalized:
        return sorted(every)
    for path in normalized:
        if path_kind(path) in {"docs", "wall", "website"}:
            continue
        if not path.startswith(("cmd/", "internal/")):
            return sorted(every)
        selected.update(
            check
            for check, packages in NATIVE_CHECK_PACKAGES.items()
            if within(path, packages)
        )
        if path.endswith(COMPILED_SUFFIXES):
            return sorted(every)
        if not path.endswith(".go"):
            continue
        source = root / path
        if not source.is_file():
            # Deleted, so its build constraints are unknown.
            return sorted(every)
        content = source.read_text(errors="replace")
        if PLATFORM_SUFFIX.search(path) or PLATFORM_SOURCE.search(content):
            selected.update(("macos", "windows"))
        if SECURITY_KEY_SOURCE.search(content):
            selected.add("security-key")
        directories.add(source.parent)
    # vet on Linux skips cgo files, so only a macOS build compiles them.
    if "macos" not in selected and any(
        CGO_IMPORT.search(sibling.read_text(errors="replace"))
        for directory in directories
        for sibling in directory.glob("*.go")
    ):
        selected.add("macos")
    return sorted(selected)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--github-output", action="store_true")
    args = parser.parse_args()
    paths = list(sys.stdin)

    if args.github_output:
        print(f"scope={classify(paths)}")
        print(f"website_affected={str(affects_website(paths)).lower()}")
        print(f"native_checks={json.dumps(native_checks(paths), separators=(',', ':'))}")
        return
    print(classify(paths))


if __name__ == "__main__":
    main()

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

# Checks that need a macOS or Windows runner, and the packages that select each
# one on a PR: those it tests plus the credential and file code beneath them.
# Main and the release run every check whatever changed, and PRs always vet the
# darwin and windows sources on Linux.
NATIVE_CHECK_PACKAGES = {
    "macos": {
        "internal/artifacts",
        "internal/auth",
        "internal/cli/certificates",
        "internal/config",
        "internal/rootfs",
        "internal/screenshots",
        "internal/secureopen",
    },
    "security-key": {
        "internal/appleauth",
        "internal/cli/web",
        "internal/securitykey",
        "internal/web",
    },
    "telemetry-windows": {
        "internal/config",
        "internal/rootfs",
        "internal/secureopen",
        "internal/telemetry",
    },
    "windows": {
        "internal/auth",
        "internal/cli/auth",
        "internal/cli/certificates",
        "internal/cli/shared",
        "internal/cli/xcode",
        "internal/config",
        "internal/rootfs",
        "internal/screenshots",
        "internal/secureopen",
        "internal/workflow",
        "internal/xcode",
    },
}
PLATFORM_SOURCE = re.compile(
    r"^//go:build .*\b(?:cgo|darwin|linux|unix|windows)\b|\bruntime\.GOOS\b", re.MULTILINE
)
PLATFORM_SUFFIX = re.compile(r"_(?:darwin|linux|windows)(?:_[a-z0-9]+)?(?:_test)?\.go$")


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


def native_checks(paths: Iterable[str], root: Path = REPO_ROOT) -> list[str]:
    """Select the native checks a change can affect, and all of them when unsure."""
    every = set(NATIVE_CHECK_PACKAGES)
    selected: set[str] = set()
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
            if any(path.startswith(package + "/") for package in packages)
        )
        if not path.endswith(".go"):
            continue
        source = root / path
        if not source.is_file():
            # Deleted, so its build constraints are unknown.
            return sorted(every)
        if PLATFORM_SUFFIX.search(path) or PLATFORM_SOURCE.search(source.read_text(errors="replace")):
            selected.update(("macos", "windows"))
        # vet on Linux skips cgo files, so only a macOS build compiles them.
        if any('import "C"' in sibling.read_text(errors="replace") for sibling in source.parent.glob("*.go")):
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

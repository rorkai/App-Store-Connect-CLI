#!/usr/bin/env python3
from __future__ import annotations

import argparse
import sys
from pathlib import Path

from doc_links import extract_targets, is_within_root, normalize_target


DEFAULT_DOC_GLOBS = (
    "README.md",
    "CLAUDE.md",
    "CONTRIBUTING.md",
    "SUPPORT.md",
    "docs/**/*.md",
)


def has_exact_case_path(repo_root: Path, target: Path) -> bool:
    try:
        rel = target.relative_to(repo_root)
    except ValueError:
        return False
    current = repo_root
    for part in rel.parts:
        try:
            entries = {entry.name for entry in current.iterdir()}
        except OSError:
            return False
        if part not in entries:
            return False
        current = current / part
    return current.exists()


def extract_at_includes(text: str) -> list[str]:
    targets: list[str] = []
    for raw_line in text.splitlines():
        line = raw_line.strip()
        if line.startswith("@") and len(line) > 1 and " " not in line:
            targets.append(line[1:])
    return targets


def iter_doc_files(repo_root: Path, explicit_paths: list[str]) -> list[Path]:
    if explicit_paths:
        files = []
        for raw in explicit_paths:
            path = (repo_root / raw).resolve()
            if path.is_file():
                files.append(path)
        return sorted(set(files))

    files = set()
    for pattern in DEFAULT_DOC_GLOBS:
        files.update(path for path in repo_root.glob(pattern) if path.is_file())
    return sorted(files)


def check_files(repo_root: Path, files: list[Path]) -> list[str]:
    errors: list[str] = []
    repo_root = repo_root.resolve()
    for path in files:
        path = path.resolve()
        text = path.read_text()
        rel_source = path.relative_to(repo_root)
        for target in extract_targets(text):
            normalized = normalize_target(target, allow_root_relative=False)
            if normalized is None:
                continue
            resolved = (path.parent / normalized).resolve()
            if not is_within_root(repo_root, resolved):
                errors.append(
                    f"{rel_source}: local docs target {normalized!r} escapes repository root"
                )
                continue
            if not resolved.exists():
                errors.append(
                    f"{rel_source}: missing local docs target {normalized!r}"
                )
        if path.name == "CLAUDE.md":
            for target in extract_at_includes(text):
                resolved = (path.parent / target).resolve()
                if not is_within_root(repo_root, resolved):
                    errors.append(
                        f"{rel_source}: include target {target!r} escapes repository root"
                    )
                elif not has_exact_case_path(repo_root, resolved):
                    errors.append(
                        f"{rel_source}: include target {target!r} missing or wrong case"
                    )
    return errors


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Validate local links in repo docs.")
    parser.add_argument("paths", nargs="*", help="Optional subset of doc files to check.")
    args = parser.parse_args(argv)

    repo_root = Path(__file__).resolve().parents[1]
    files = iter_doc_files(repo_root, args.paths)
    errors = check_files(repo_root, files)
    if errors:
        print("Repository docs validation failed:", file=sys.stderr)
        for error in errors:
            print(f"  - {error}", file=sys.stderr)
        return 1

    print(f"Repository docs validation passed for {len(files)} file(s).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

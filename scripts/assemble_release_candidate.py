#!/usr/bin/env python3
"""Join exact-source, platform-specific intermediates into qualified release assets."""
import argparse
import gzip
import hashlib
import io
from pathlib import Path
import re
import stat
import tarfile
import zipfile

# 1980-01-01T00:00:00Z, the earliest timestamp ZIP can store.
ARCHIVE_MTIME = 315532800


def expected_binary_names(version: str) -> tuple[str, ...]:
    return (
        f"asc_{version}_macOS_amd64",
        f"asc_{version}_macOS_arm64",
        f"asc_{version}_linux_amd64",
        f"asc_{version}_linux_arm64",
        f"asc_{version}_windows_amd64.exe",
    )


def archive_name(binary_name: str) -> str:
    if binary_name.endswith('.exe'):
        return binary_name.removesuffix('.exe') + '.zip'
    return binary_name + '.tar.gz'


def expected_artifact_names(version: str) -> tuple[str, ...]:
    binaries = expected_binary_names(version)
    return binaries + tuple(archive_name(name) for name in binaries)


def archive_bytes(binary_name, data):
    """Wrap one binary in a reproducible archive: fixed mtime, root owner, one member."""
    buffer = io.BytesIO()
    if binary_name.endswith('.exe'):
        info = zipfile.ZipInfo('asc.exe', date_time=(1980, 1, 1, 0, 0, 0))
        info.create_system = 3
        info.external_attr = (stat.S_IFREG | 0o755) << 16
        info.compress_type = zipfile.ZIP_DEFLATED
        with zipfile.ZipFile(buffer, 'w') as archive:
            archive.writestr(info, data, compresslevel=9)
    else:
        info = tarfile.TarInfo('asc')
        info.size = len(data)
        info.mode = 0o755
        info.mtime = ARCHIVE_MTIME
        with gzip.GzipFile(filename='', mode='wb', fileobj=buffer, compresslevel=9, mtime=ARCHIVE_MTIME) as compressed:
            with tarfile.open(fileobj=compressed, mode='w', format=tarfile.USTAR_FORMAT) as archive:
                archive.addfile(info, io.BytesIO(data))
    return buffer.getvalue()


def read_lane(path, expected_names, expected_sha):
    entries = {}
    try:
        with tarfile.open(path) as archive:
            for member in archive:
                if member.name == 'release' and member.isdir():
                    continue
                if not member.isfile() or member.name in entries:
                    raise ValueError(f'{path}: nonregular or duplicate member {member.name}')
                if member.name not in {'commit', *('release/' + name for name in expected_names)}:
                    raise ValueError(f'{path}: unexpected member {member.name}')
                if member.mode & ~0o777 or (member.name != 'commit' and not member.mode & 0o111):
                    raise ValueError(f'{path}: invalid executable mode for {member.name}')
                data = archive.extractfile(member).read()
                if not data:
                    raise ValueError(f'{path}: empty member {member.name}')
                entries[member.name] = (data, member.mode)
    except (tarfile.TarError, OSError) as error:
        raise ValueError(f'{path}: unreadable archive: {error}') from error
    expected = {'commit', *('release/' + name for name in expected_names)}
    if set(entries) != expected:
        raise ValueError(f'{path}: incomplete platform asset set')
    if entries['commit'][0].strip() != expected_sha.encode():
        raise ValueError(f'{path}: source commit does not match {expected_sha}')
    return {name: entries['release/' + name] for name in expected_names}


def assemble(macos, portable, output, version, expected_sha):
    if not re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+', version):
        raise ValueError('version must match x.y.z')
    if not re.fullmatch(r'[0-9a-f]{40}', expected_sha):
        raise ValueError('expected source must be a full commit SHA')
    output = Path(output)
    if output.exists() or output.is_symlink():
        raise ValueError('output must not already exist')
    mac_names = [f'asc_{version}_macOS_{arch}' for arch in ('amd64', 'arm64')]
    portable_names = [f'asc_{version}_linux_{arch}' for arch in ('amd64', 'arm64')] + [f'asc_{version}_windows_amd64.exe']
    assets = read_lane(macos, mac_names, expected_sha)
    assets.update(read_lane(portable, portable_names, expected_sha))
    # Do not create any output until both tar files pass the provenance and shape checks.
    release = output / 'release'
    release.mkdir(parents=True)
    lines = []
    for name in sorted(assets):
        data, mode = assets[name]
        target = release / name
        target.write_bytes(data)
        target.chmod(mode)
        lines.append(f'{hashlib.sha256(data).hexdigest()}  {name}')
    # Archive lines follow the raw lines so existing consumers see an unchanged prefix.
    for name in sorted(assets):
        data = archive_bytes(name, assets[name][0])
        target = release / archive_name(name)
        target.write_bytes(data)
        target.chmod(0o644)
        lines.append(f'{hashlib.sha256(data).hexdigest()}  {target.name}')
    (release / f'asc_{version}_checksums.txt').write_text('\n'.join(lines) + '\n')
    (output / 'commit').write_text(expected_sha + '\n')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--macos', required=True, type=Path)
    parser.add_argument('--portable', required=True, type=Path)
    parser.add_argument('--output', required=True, type=Path)
    parser.add_argument('--version', required=True)
    parser.add_argument('--expected-sha', required=True)
    args = parser.parse_args()
    assemble(args.macos, args.portable, args.output, args.version, args.expected_sha)


if __name__ == '__main__':
    main()

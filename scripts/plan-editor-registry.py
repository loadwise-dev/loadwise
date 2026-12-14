"""Validate a local set of release VSIX assets and print the registry upload plan."""

import argparse
import hashlib
import json
import re
import xml.etree.ElementTree as xml
from pathlib import Path
from zipfile import BadZipFile, ZIP_DEFLATED, ZIP_STORED, ZipFile


TARGETS = tuple(f"{system}-{arch}" for system in ("darwin", "linux", "win32") for arch in ("arm64", "x64"))
MAX_MANIFEST_BYTES = 1 << 20
PRE_RELEASE_ID = "Microsoft.VisualStudio.Code.PreRelease"


def read_manifest(archive, name):
    entry = archive.getinfo(name)
    # ZipExtFile only bounds decompression for deflated entries. Stored entries need no decompression.
    if entry.compress_type not in (ZIP_STORED, ZIP_DEFLATED):
        raise ValueError(f"Unsupported VSIX manifest compression: {name}")
    if entry.file_size > MAX_MANIFEST_BYTES:
        raise ValueError(f"Manifest exceeds {MAX_MANIFEST_BYTES} bytes: {name}")
    with archive.open(entry) as stream:
        contents = stream.read(MAX_MANIFEST_BYTES + 1)
    if len(contents) != entry.file_size:
        raise ValueError(f"Manifest size does not match the ZIP directory: {name}")
    return contents


def inspect_vsix(filename, expected, prerelease):
    publisher, name, version, target = (expected[key] for key in ("publisher", "name", "version", "target"))
    with ZipFile(filename) as archive:
        package = json.loads(read_manifest(archive, "extension/package.json"))
        manifest = xml.fromstring(read_manifest(archive, "extension.vsixmanifest"))
    identity = manifest.find(".//{*}Identity")
    if identity is None or any(
        identity.get(key) != value
        for key, value in {"Publisher": publisher, "Id": name, "Version": version, "TargetPlatform": target}.items()
    ):
        raise ValueError(f"{filename.name}: VSIX identity, version or target does not match")
    if any(package.get(key) != value for key, value in {"publisher": publisher, "name": name, "version": version}.items()):
        raise ValueError(f"{filename.name}: extension package identity or version does not match")
    engine = package.get("engines", {}).get("vscode")
    if not isinstance(engine, str) or not engine:
        raise ValueError(f"{filename.name}: missing VS Code engine range")
    markers = [item.get("Value") for item in manifest.findall(".//{*}Property") if item.get("Id") == PRE_RELEASE_ID]
    if markers != (["true"] if prerelease else []):
        raise ValueError(f"{filename.name}: VSIX pre-release marker does not match the channel")
    return engine


def make_plan(metadata, directory, editor, channel):
    tag = metadata.get("tagName", "")
    if not re.fullmatch(r"v(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", tag):
        raise ValueError("Expected a numeric editor release tag such as v0.8.0")
    prerelease = channel == "pre-release"
    if metadata.get("isPrerelease") is not prerelease:
        raise ValueError("The GitHub release flag does not match the requested registry channel")
    version = tag[1:]
    publisher, name = editor["publisher"], editor["name"]
    filenames = {f"{name}-{version}-{target}.vsix": target for target in TARGETS}
    assets = [asset for asset in metadata["assets"] if asset.get("name") in filenames]
    if len(assets) != len(TARGETS) or {asset["name"] for asset in assets} != set(filenames):
        raise ValueError("Expected one release asset for each of the six editor targets")
    plan_assets = []
    for asset in sorted(assets, key=lambda item: item["name"]):
        filename = directory / asset["name"]
        target = filenames[filename.name]
        with filename.open("rb") as stream:
            digest = "sha256:" + hashlib.file_digest(stream, "sha256").hexdigest()
        if digest != asset.get("digest") or filename.stat().st_size != asset.get("size"):
            raise ValueError(f"{filename.name}: local size or digest does not match the GitHub release")
        engine = inspect_vsix(
            filename, {"publisher": publisher, "name": name, "version": version, "target": target}, prerelease
        )
        plan_assets.append({"target": target, "file": filename.name, "digest": digest, "vscode": engine})
    if len({asset["vscode"] for asset in plan_assets}) != 1:
        raise ValueError("Expected the same VS Code engine range on all six targets")
    return {"extension": f"{publisher}.{name}", "version": version, "channel": channel, "assets": plan_assets}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("metadata", type=Path, help="GitHub release JSON with tagName, isPrerelease and assets")
    parser.add_argument("directory", type=Path, help="Directory containing the six downloaded VSIX files")
    parser.add_argument("--channel", choices=("stable", "pre-release"), default="stable")
    options = parser.parse_args()
    editor_path = Path(__file__).resolve().parents[1] / "editor/package.json"
    try:
        plan = make_plan(
            json.loads(options.metadata.read_text(encoding="utf-8-sig")),
            options.directory,
            json.loads(editor_path.read_text(encoding="utf-8")),
            options.channel,
        )
    except (BadZipFile, KeyError, OSError, TypeError, ValueError, xml.ParseError) as error:
        parser.error(str(error))
    print(json.dumps(plan, indent=2))


if __name__ == "__main__":
    main()

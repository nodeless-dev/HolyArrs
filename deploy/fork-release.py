#!/usr/bin/env python3
"""Build a Docker deployment ZIP without running Docker."""

import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
ARCHES = ("amd64", "arm64")
CA_URL = "https://curl.se/ca/cacert.pem"


def run(*command, env=None):
    subprocess.run(command, cwd=ROOT, env=env, check=True)


def sha256_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def write_rootfs(output, binary, ca):
    with tarfile.open(output, "w:gz", compresslevel=6) as archive:
        for directory, mode, owner in (("config", 0o755, 1000), ("tmp", 0o1777, 0)):
            entry = tarfile.TarInfo(directory)
            entry.type, entry.mode = tarfile.DIRTYPE, mode
            entry.uid = entry.gid = owner
            archive.addfile(entry)

        def root_owner(entry):
            entry.uid = entry.gid = 0
            entry.uname = entry.gname = "root"
            return entry

        archive.add(binary, "holyarrs", filter=root_owner)
        archive.add(ca, "etc/ssl/certs/ca-certificates.crt", filter=root_owner)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    parser.add_argument("--output", type=Path, required=True, help="directory for the ZIP and its checksum")
    parser.add_argument("--built-frontend", action="store_true", help="reuse the existing app/frontend/dist")
    args = parser.parse_args()
    version = (ROOT / "VERSION").read_text().strip()
    if not re.fullmatch(r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", version):
        parser.error("VERSION must be MAJOR.MINOR.PATCH")
    output = args.output.resolve()
    filename = f"holyarrs-compat-{version}-docker.zip"
    checksum_name = filename + ".sha256"
    if (output / filename).exists() or (output / checksum_name).exists():
        parser.error(f"release already exists in {output}")

    if not args.built_frontend:
        run("npm", "--prefix", "app/frontend", "ci", "--ignore-scripts", "--no-audit", "--no-fund")
        run("npm", "--prefix", "app/frontend", "run", "build", env={**os.environ, "HOLYARRS_BUILD_ID": version})
    if not (ROOT / "app/frontend/dist/index.html").is_file():
        parser.error("the built frontend is missing")

    with tempfile.TemporaryDirectory(prefix="holyarrs-fork-release-") as directory:
        work = Path(directory)
        stage = work / "docker"
        stage.mkdir()
        ca = work / "cacert.pem"
        run("curl", "--fail", "--silent", "--show-error", "--location", CA_URL, "-o", str(ca))
        for arch in ARCHES:
            print(f"Building linux/{arch}", flush=True)
            binary = work / "holyarrs"
            run(args.go, "build", "-trimpath", "-buildvcs=false", "-ldflags", f"-s -w -X main.version={version}",
                "-o", str(binary), "./app/backend/cmd/holyarrs",
                env={**os.environ, "CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": arch})
            binary.chmod(0o755)
            write_rootfs(stage / f"rootfs-{arch}.tar.gz", binary, ca)
            binary.unlink()
        for filename_template in ("Dockerfile", "compose.yaml", "DEPLOIEMENT.md"):
            template = (ROOT / "deploy/fork" / filename_template).read_text()
            (stage / filename_template).write_text(template.replace("@VERSION@", version))
        shutil.copyfile(ROOT / "LICENSE", stage / "LICENSE")
        checksums = [f"{sha256_file(path)}  {path.name}" for path in sorted(stage.iterdir())]
        (stage / "SHA256SUMS").write_text("\n".join(checksums) + "\n")

        bundle = work / filename
        with zipfile.ZipFile(bundle, "w") as archive:
            for path in sorted(stage.iterdir()):
                method = zipfile.ZIP_STORED if path.name.endswith(".tar.gz") else zipfile.ZIP_DEFLATED
                archive.write(path, path.name, compress_type=method)
        output.mkdir(parents=True, exist_ok=True)
        (work / checksum_name).write_text(f"{sha256_file(bundle)}  {filename}\n")
        shutil.move(bundle, output / filename)
        shutil.move(work / checksum_name, output / checksum_name)
    print(output / filename)


if __name__ == "__main__":
    main()

#!/usr/bin/env python3
"""Install only a reviewed Terraform release on Linux x86_64 CI runners."""
import argparse
import hashlib
from pathlib import Path
import platform
import shutil
import subprocess
import tempfile
import zipfile

# SHA-256 recorded before HCSEC-2026-64 (2026-12-05):
# https://github.com/cashapp/hermit-packages/blob/538c90bb7d5b878e226f3cb65b4fd2e941a9e42a/terraform.hcl
# Never refresh this value from the same live endpoint as the archive.
SHA256 = {
    "1.16.4": "dc94af0eef1147718ad7c8daea792ed199e3e0492eec180d0adafa2a65a879df",
}


def install_archive(archive, destination, expected):
    with archive.open("rb") as source:
        actual = hashlib.file_digest(source, "sha256").hexdigest()
        if actual != expected:
            raise ValueError("Terraform archive SHA-256 mismatch; refusing installation")
        source.seek(0)
        with zipfile.ZipFile(source) as package:
            # Extract only the executable, not arbitrary archive paths.
            with package.open("terraform") as executable:
                destination.mkdir(parents=True, exist_ok=True)
                with tempfile.NamedTemporaryFile(dir=destination, delete=False) as staged:
                    temporary = Path(staged.name)
                    try:
                        shutil.copyfileobj(executable, staged)
                        staged.close()
                        temporary.chmod(0o755)
                        temporary.replace(destination / "terraform")
                    finally:
                        temporary.unlink(missing_ok=True)


def install(version, destination):
    if platform.system() != "Linux" or platform.machine() != "x86_64":
        raise ValueError("Only Linux x86_64 Terraform artifacts are approved for CI")
    if version not in SHA256:
        raise ValueError("Terraform version has no reviewed SHA-256")
    with tempfile.TemporaryDirectory() as directory:
        archive = Path(directory) / "terraform.zip"
        url = f"https://releases.hashicorp.com/terraform/{version}/terraform_{version}_linux_amd64.zip"
        subprocess.run(
            ["curl", "--fail", "--silent", "--show-error", "--location",
             "--proto", "=https", "--proto-redir", "=https", url, "-o", str(archive)],
            check=True,
        )
        install_archive(archive, destination, SHA256[version])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version")
    parser.add_argument("destination", type=Path)
    args = parser.parse_args()
    install(args.version, args.destination)

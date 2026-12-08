"""Credentialless tests of the Terraform artifact verification boundary."""
import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import terraform_install


class TerraformInstallTest(unittest.TestCase):
    def test_archive_is_verified_before_install_and_only_binary_is_extracted(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            archive = root / "terraform.zip"
            destination = root / "bin"
            with zipfile.ZipFile(archive, "w") as package:
                package.writestr("terraform", b"fixture")
                package.writestr("../unexpected", b"not extracted")
            expected = hashlib.sha256(archive.read_bytes()).hexdigest()
            with self.assertRaisesRegex(ValueError, "SHA-256 mismatch"):
                terraform_install.install_archive(archive, destination, "0" * 64)
            self.assertFalse(destination.exists())
            terraform_install.install_archive(archive, destination, expected)
            self.assertEqual((destination / "terraform").read_bytes(), b"fixture")
            self.assertEqual((destination / "terraform").stat().st_mode & 0o777, 0o755)
            self.assertFalse((root / "unexpected").exists())
            with self.assertRaises(ValueError):
                terraform_install.install_archive(archive, destination, "0" * 64)
            self.assertEqual((destination / "terraform").read_bytes(), b"fixture")

    @patch("terraform_install.subprocess.run")
    @patch("terraform_install.platform.machine", return_value="x86_64")
    @patch("terraform_install.platform.system", return_value="Linux")
    def test_unapproved_version_never_downloads(self, system, machine, run):
        with self.assertRaisesRegex(ValueError, "no reviewed SHA-256"):
            terraform_install.install("latest", Path("/unused"))
        run.assert_not_called()

    @patch("terraform_install.subprocess.run")
    @patch("terraform_install.platform.machine", return_value="aarch64")
    @patch("terraform_install.platform.system", return_value="Linux")
    def test_unapproved_architecture_never_downloads(self, system, machine, run):
        with self.assertRaisesRegex(ValueError, "Only Linux x86_64"):
            terraform_install.install("1.16.4", Path("/unused"))
        run.assert_not_called()

    def test_ci_versions_have_reviewed_hashes(self):
        root = Path(__file__).resolve().parents[2]
        for layer in ("gcp", "mypage-platform", "mypage-oauth-ttl"):
            version = (root / "infra" / layer / ".terraform-version").read_text().strip()
            self.assertIn(version, terraform_install.SHA256)


if __name__ == "__main__":
    unittest.main()

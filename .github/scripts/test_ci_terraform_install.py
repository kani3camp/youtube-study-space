"""Credentialless tests of the Terraform artifact verification boundary."""
import hashlib
from pathlib import Path
import re
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import terraform_install
from test_ci_workflows import ROOT, load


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
        for layer in ("gcp", "mypage-platform", "mypage-oauth-ttl"):
            version = (ROOT / "infra" / layer / ".terraform-version").read_text().strip()
            self.assertIn(version, terraform_install.SHA256)


class TerraformInstallCallerTest(unittest.TestCase):
    """Every Terraform execution boundary must obtain the CLI through the pinned installer."""

    @staticmethod
    def setup_step(layer):
        return (
            f'terraform_version="$(cat infra/{layer}/.terraform-version)"\n'
            'install_dir="$(mktemp -d "$RUNNER_TEMP/terraform-bin.XXXXXX")"\n'
            'python3 .github/scripts/terraform_install.py "$terraform_version" "$install_dir"\n'
            'echo "$install_dir" >> "$GITHUB_PATH"\n'
        )

    def test_authenticated_plan_and_apply_install_the_pinned_version_file(self):
        for workflow, layer, jobs in (
            ("gcp-terraform-authenticated.yml", "gcp", ("normal_plan", "normal_apply")),
            ("mypage-foundation-authenticated.yml", "mypage-platform", ("foundation_plan", "foundation_apply")),
        ):
            document = load(ROOT / ".github/workflows" / workflow)
            # A workflow-level literal would drift from the version file Terraform roots require.
            self.assertNotIn("TERRAFORM_VERSION", document.get("env") or {})
            for job in jobs:
                with self.subTest(workflow=workflow, job=job):
                    steps = [step for step in document["jobs"][job]["steps"] if step.get("name") == "Setup Terraform"]
                    self.assertEqual(len(steps), 1)
                    self.assertEqual(steps[0]["run"], self.setup_step(layer))
                    self.assertNotIn("uses", steps[0])

    def test_validation_image_installs_the_pinned_version_file(self):
        dockerfile = (ROOT / ".github/ci-validation/Dockerfile").read_text()
        self.assertIn("COPY scripts/terraform_install.py /opt/ci-build/terraform_install.py\n", dockerfile)
        self.assertIn('python /opt/ci-build/terraform_install.py "$TERRAFORM_VERSION" /usr/local/bin', dockerfile)
        action = (ROOT / ".github/actions/prepare-ci-validation/action.yml").read_text()
        self.assertIn('--build-arg "TERRAFORM_VERSION=$(cat infra/gcp/.terraform-version)"', action)

    def test_no_other_terraform_download_or_live_checksum_path(self):
        forbidden = re.compile(r"hashicorp/setup-terraform|releases\.hashicorp\.com|terraform_\S*SHA256SUMS")
        paths = [
            ROOT / ".github/ci-validation/Dockerfile",
            *(ROOT / ".github/workflows").glob("*.y*ml"),
            *(ROOT / ".github/actions").rglob("*.y*ml"),
        ]
        self.assertGreater(len(paths), 2)
        for path in paths:
            with self.subTest(path=path.relative_to(ROOT)):
                self.assertIsNone(forbidden.search(path.read_text()))


if __name__ == "__main__":
    unittest.main()

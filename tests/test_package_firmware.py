import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
import zipfile


SCRIPT = Path(__file__).resolve().parents[1] / "tools" / "package_firmware.py"
RELEASE = "https://github.com/Curtion/esp32-airdrop/releases/tag/v0.2.0"
BINARIES = {
    "bootloader/bootloader.bin": b"a",
    "partition_table/partition-table.bin": b"abc",
    "esp32-airdrop.bin": bytes(range(256)),
}


class PackageFirmwareTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name)
        self.build = self.base / "build"
        self.output = self.base / "dist"
        for file, data in BINARIES.items():
            path = self.build / file
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        # The order in the IDF JSON carries no meaning.
        self.args = {
            "flash_settings": {"flash_mode": "dio", "flash_freq": "80m", "flash_size": "16MB"},
            "extra_esptool_args": {"chip": "esp32c5"},
            "flash_files": {"0x10000": "esp32-airdrop.bin", "0x2000": "bootloader/bootloader.bin",
                            "0x8000": "partition_table/partition-table.bin"},
            "app": {"offset": "0x10000", "file": "esp32-airdrop.bin", "encrypted": "false"},
            "bootloader": {"offset": "0x2000", "file": "bootloader/bootloader.bin", "encrypted": "false"},
            "partition-table": {"offset": "0x8000", "file": "partition_table/partition-table.bin",
                                "encrypted": "false"},
        }
        self.args_file = self.build / "flasher_args.json"
        self.args_file.write_text(json.dumps(self.args), encoding="utf-8")
        (self.build / "merged.bin").write_bytes(b"unused")

    def package(self, *options, check=True):
        return subprocess.run([
            sys.executable, str(SCRIPT), "--build-dir", self.build, "--output-dir", self.output,
            "--tag", "v0.2.0", "--published-at", "2026-12-07T00:00:00Z", "--release-url", RELEASE,
            *options,
        ], capture_output=True, text=True, check=check)

    def test_release_archive_and_pages_publish_identical_partition_files_and_manifest(self):
        self.package()
        firmware = self.output / "firmware"
        manifest = json.loads((firmware / "manifest.json").read_bytes())
        self.assertEqual(manifest, {
            "schemaVersion": 1, "version": "0.2.0", "tag": "v0.2.0", "chip": "esp32c5",
            "publishedAt": "2026-12-07T00:00:00Z", "releaseUrl": RELEASE,
            "flashSettings": {"flashMode": "dio", "flashFreq": "80m", "flashSize": "16MB"},
            "parts": [
                {"name": "bootloader", "file": "bootloader.bin", "offset": "0x2000", "size": 1,
                 "sha256": "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"},
                {"name": "partition-table", "file": "partition-table.bin", "offset": "0x8000", "size": 3,
                 "sha256": "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
                {"name": "app", "file": "esp32-airdrop.bin", "offset": "0x10000", "size": 256,
                 "sha256": "40aff2e9d2d8922e47afd4648e6967497158785fbd1da870e7110266bf944880"},
            ],
        })
        expected = {Path(file).name: data for file, data in BINARIES.items()}
        expected["manifest.json"] = (firmware / "manifest.json").read_bytes()
        self.assertEqual({p.name: p.read_bytes() for p in firmware.iterdir()}, expected)
        with zipfile.ZipFile(self.output / "esp32-airdrop-firmware-v0.2.0.zip") as archive:
            self.assertCountEqual(archive.namelist(), expected)
            self.assertEqual({name: archive.read(name) for name in archive.namelist()}, expected)

    def test_host_download_metadata_describes_release_executable(self):
        host = self.base / "esp32-airdrop-windows-amd64-v0.2.0.exe"
        host.write_bytes(b"hello")
        url = RELEASE.replace("/tag/", "/download/") + "/" + host.name
        self.package("--host-file", host, "--host-url", url)
        manifest = json.loads((self.output / "firmware" / "manifest.json").read_bytes())
        self.assertEqual(manifest["host"], {
            "windowsAmd64Url": url, "fileName": host.name, "size": 5,
            "sha256": "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
        })
        self.assertFalse((self.output / "firmware" / host.name).exists())

    def test_missing_build_inputs_fail_with_the_file_name_and_keep_previous_package(self):
        self.package()
        previous = (self.output / "esp32-airdrop-firmware-v0.2.0.zip").read_bytes()
        for path in [self.args_file, *(self.build / name for name in BINARIES)]:
            with self.subTest(path=path):
                data = path.read_bytes()
                path.unlink()
                result = self.package(check=False)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(path.name, result.stderr)
                self.assertEqual((self.output / "esp32-airdrop-firmware-v0.2.0.zip").read_bytes(), previous)
                path.write_bytes(data)

    def test_wrong_chip_or_partition_metadata_cannot_publish_an_incorrect_flash_plan(self):
        for field, value, error in [
            ("extra_esptool_args", {"chip": "esp32s3"}, "esp32c5"),
            ("app", {"file": "bootloader/bootloader.bin", "offset": "0x10000"}, "app"),
            ("partition-table", {"file": "partition_table/partition-table.bin", "offset": "0x9000"},
             "partition-table"),
        ]:
            with self.subTest(field=field):
                self.args_file.write_text(json.dumps({**self.args, field: value}), encoding="utf-8")
                result = self.package(check=False)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(error, result.stderr)
                self.assertFalse(self.output.exists())

    def test_published_at_is_utc_even_when_the_input_includes_a_local_offset(self):
        self.package("--published-at", "2026-12-07T08:00:00+08:00")
        manifest = json.loads((self.output / "firmware" / "manifest.json").read_bytes())
        self.assertEqual(manifest["publishedAt"], "2026-12-07T00:00:00Z")

    def test_failed_zip_replacement_restores_previous_deployable_directory(self):
        self.output.mkdir()
        (self.output / "esp32-airdrop-firmware-v0.2.0.zip").mkdir()
        firmware = self.output / "firmware"
        firmware.mkdir()
        (firmware / "previous.bin").write_bytes(b"previous")
        self.assertNotEqual(self.package(check=False).returncode, 0)
        self.assertEqual({p.name: p.read_bytes() for p in firmware.iterdir()},
                         {"previous.bin": b"previous"})

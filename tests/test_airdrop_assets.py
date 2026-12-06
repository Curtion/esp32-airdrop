from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
from pathlib import Path
import plistlib
import subprocess
import sys
import tempfile
import unittest

from cryptography import x509
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa


ROOT = Path(__file__).resolve().parents[1]


class AirDropAssetTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.base = Path(self.temp.name)
        self.config = self.base / "sdkconfig.json"
        self.config.write_text(json.dumps({
            "BRIDGE_DISPLAY_NAME": "桥接器 / 🍎",
            "BRIDGE_FIRMWARE_VERSION": "2.3.4",
        }), encoding="utf-8")

    def generate(self, build):
        subprocess.run([
            "cmake", f"-DBRIDGE_ASSETS_DIR={build}", f"-DPYTHON={sys.executable}",
            f"-DSDKCONFIG_JSON={self.config}", "-P", str(ROOT / "main" / "generate_assets.cmake"),
        ], check=True, capture_output=True)

    def test_clean_build_creates_matching_self_signed_rsa_2048_identity(self):
        build = self.base / "build"
        self.generate(build)
        cert = x509.load_der_x509_certificate((build / "bridge_certificate.der").read_bytes())
        key = serialization.load_der_private_key((build / "bridge_private_key.der").read_bytes(), None)
        self.assertIsInstance(key, rsa.RSAPrivateKey)
        self.assertEqual(key.key_size, 2048)
        self.assertEqual(key.public_key().public_numbers(), cert.public_key().public_numbers())
        cert.verify_directly_issued_by(cert)

    def test_reconfiguration_reuses_identity_and_an_independent_clean_build_gets_its_own(self):
        first, second = self.base / "build", self.base / "fresh"
        self.generate(first)
        original = (first / "bridge_certificate.der").read_bytes()
        self.config.write_text(json.dumps({
            "BRIDGE_DISPLAY_NAME": "Renamed", "BRIDGE_FIRMWARE_VERSION": "3.0",
        }), encoding="utf-8")
        self.generate(first)
        self.generate(second)
        self.assertEqual(original, (first / "bridge_certificate.der").read_bytes())
        self.assertNotEqual(original, (second / "bridge_certificate.der").read_bytes())
        self.assertNotEqual(hashlib.sha256((first / "bridge_private_key.der").read_bytes()).digest(),
                            hashlib.sha256((second / "bridge_private_key.der").read_bytes()).digest())

    def test_parallel_generators_all_observe_the_same_matching_identity(self):
        build = self.base / "parallel"

        def build_identity(_):
            self.generate(build)
            cert = x509.load_der_x509_certificate((build / "bridge_certificate.der").read_bytes())
            key = serialization.load_der_private_key((build / "bridge_private_key.der").read_bytes(), None)
            self.assertEqual(key.public_key().public_numbers(), cert.public_key().public_numbers())
            return cert.serial_number

        with ThreadPoolExecutor(max_workers=6) as pool:
            identities = set(pool.map(build_identity, range(6)))
        self.assertEqual(len(identities), 1)

    def test_discover_request_advertises_support_flags_as_a_binary_plist(self):
        build = self.base / "build"
        self.generate(build)
        body = (build / "bridge_discover_request.bplist").read_bytes()
        self.assertEqual(plistlib.loads(body, fmt=plistlib.FMT_BINARY), {"DeviceSupportFlags": 111611})

    def test_discover_answer_contains_configured_name_version_and_captured_media_data(self):
        build = self.base / "build"
        self.generate(build)
        response = plistlib.loads((build / "bridge_answer.bplist").read_bytes(), fmt=plistlib.FMT_BINARY)
        self.assertEqual(response["ReceiverComputerName"], "桥接器 / 🍎")
        self.assertEqual(response["BridgeFirmwareVersion"], "2.3.4")
        self.assertEqual(response["ReceiverModelName"], "MacBookPro18,3")
        self.assertIs(response["IsAirDropable"], True)
        media = response["ReceiverMediaCapabilities"]
        self.assertIsInstance(media, bytes)
        # SHA-256 of the captured UTF-8 media capability table, including key order.
        self.assertEqual(hashlib.sha256(media).hexdigest(),
                         "9f505d8a26a6ff2e9c98147ee57177188387553345f8a58f190a26321ab91a6b")

    def test_interrupted_rebuild_repairs_a_mismatched_certificate_and_private_key(self):
        build, other = self.base / "build", self.base / "other"
        self.generate(build)
        self.generate(other)
        key_path = build / "bridge_private_key.der"
        key_path.write_bytes((other / key_path.name).read_bytes())

        self.generate(build)
        cert = x509.load_der_x509_certificate((build / "bridge_certificate.der").read_bytes())
        key = serialization.load_der_private_key(key_path.read_bytes(), None)
        self.assertEqual(key.public_key().public_numbers(), cert.public_key().public_numbers())
        cert.verify_directly_issued_by(cert)

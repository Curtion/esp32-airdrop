"""Build-local credentials and binary plist for the bridge AirDrop endpoint."""
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import plistlib
import sys
import tempfile

from cryptography import x509
from cryptography.exceptions import InvalidSignature, UnsupportedAlgorithm
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import NameOID


# Captured ReceiverMediaCapabilities JSON sent as plist data.
MEDIA_CAPABILITIES = (
    '{"SupportsAdjustmentBaseResources":true,"Version":3,"Codecs":{"hvc1":{"Profiles":{'
    '"VTIsHDRAllowedOnDevice":true,"VTSupportedProfiles":[1,2,3,4],'
    '"VTDoViIsHardwareAccelerated":true,"VTDoViSupportedLevels":'
    '["01","02","03","04","05","06","07","08","09"],"VTPerProfileSupport":{'
    '"3":{"VTMaxPlaybackLevel":186,"VTIsHardwareAccelerated":true,'
    '"VTMaxDecodeLevel":186},"1":{"VTMaxPlaybackLevel":186,'
    '"VTIsHardwareAccelerated":true,"VTMaxDecodeLevel":186},"4":{'
    '"VTMaxPlaybackLevel":186,"VTIsHardwareAccelerated":true,'
    '"VTMaxDecodeLevel":186},"2":{"VTMaxPlaybackLevel":186,'
    '"VTIsHardwareAccelerated":true,"VTMaxDecodeLevel":186}},'
    '"VTDoViSupportedProfiles":["05","08"]}},"CodecSupport":{'
    '"VTIsHDRAllowedOnDevice":true,"VTCodecSupportDict":{"apcs":{'
    '"VTIsHardwareAccelerated":true},"hvc1":{"VTIsHDRAllowedOnDevice":true,'
    '"VTPerProfileSupport":{"3":{"VTMaxPlaybackLevel":186,'
    '"VTIsHardwareAccelerated":true,"VTMaxDecodeLevel":186},"1":{'
    '"VTMaxPlaybackLevel":186,"VTIsHardwareAccelerated":true,'
    '"VTMaxDecodeLevel":186},"4":{"VTMaxPlaybackLevel":186,'
    '"VTIsHardwareAccelerated":true,"VTMaxDecodeLevel":186},"2":{'
    '"VTMaxPlaybackLevel":186,"VTIsHardwareAccelerated":true,'
    '"VTMaxDecodeLevel":186}},"VTSupportedProfiles":[1,2,3,4]},"apcn":{'
    '"VTIsHardwareAccelerated":true},"apch":{"VTIsHardwareAccelerated":true},'
    '"apco":{"VTIsHardwareAccelerated":true},"ap4x":{'
    '"VTIsHardwareAccelerated":true},"ap4h":{"VTIsHardwareAccelerated":true}}}},'
    '"ContainerFormats":{"public.heif-standard":{"HeifSubtypes":["public.avci",'
    '"public.avif","public.heic","public.heics","public.heif"]}},"Vendor":{'
    '"com.apple":{"LivePhotoFormatVersion":"1","AssetBundleFormatVersion":"1"}}}'
)


def write_asset(path, content):
    # Publish a complete file. NamedTemporaryFile gives the unencrypted key mode 0600 on POSIX.
    output = tempfile.NamedTemporaryFile(dir=path.parent, delete=False)
    staging = Path(output.name)
    try:
        with output:
            output.write(content)
        staging.replace(path)
    finally:
        staging.unlink(missing_ok=True)


def generate_identity(directory):
    key_path = directory / "bridge_private_key.der"
    cert_path = directory / "bridge_certificate.der"
    try:
        key = serialization.load_der_private_key(key_path.read_bytes(), None)
        if not isinstance(key, rsa.RSAPrivateKey) or key.key_size != 2048:
            raise ValueError("Expected RSA-2048")
    except (FileNotFoundError, ValueError, TypeError, UnsupportedAlgorithm):
        key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
        write_asset(key_path, key.private_bytes(
            serialization.Encoding.DER, serialization.PrivateFormat.TraditionalOpenSSL,
            serialization.NoEncryption()))

    now = datetime.now(timezone.utc)
    try:
        cert = x509.load_der_x509_certificate(cert_path.read_bytes())
        cert.verify_directly_issued_by(cert)
        if (cert.public_key() == key.public_key()
                and cert.not_valid_before_utc <= now < cert.not_valid_after_utc):
            return
    except (FileNotFoundError, ValueError, TypeError, InvalidSignature, UnsupportedAlgorithm):
        pass

    subject = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "AirDrop Bridge")])
    cert = (x509.CertificateBuilder()
            .subject_name(subject)
            .issuer_name(subject)
            .public_key(key.public_key())
            .serial_number(x509.random_serial_number())
            .not_valid_before(now - timedelta(days=1))
            .not_valid_after(now + timedelta(days=3650))
            .sign(key, hashes.SHA256()))
    write_asset(cert_path, cert.public_bytes(serialization.Encoding.DER))


if __name__ == "__main__":
    directory, config_path = map(Path, sys.argv[1:])
    config = json.loads(config_path.read_text(encoding="utf-8"))
    generate_identity(directory)
    answer = {
        "ReceiverComputerName": config["BRIDGE_DISPLAY_NAME"],
        "BridgeFirmwareVersion": config["BRIDGE_FIRMWARE_VERSION"],
        "ReceiverModelName": "MacBookPro18,3",
        "IsAirDropable": True,
        "ReceiverMediaCapabilities": MEDIA_CAPABILITIES.encode("utf-8"),
    }
    write_asset(directory / "bridge_answer.bplist", plistlib.dumps(answer, fmt=plistlib.FMT_BINARY))
    request = {"DeviceSupportFlags": 111611}
    write_asset(directory / "bridge_discover_request.bplist", plistlib.dumps(request, fmt=plistlib.FMT_BINARY))

"""Package an ESP-IDF build for GitHub Releases and the same-origin firmware directory."""
import argparse
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import tempfile
import zipfile

if __package__:
    from .release_tag import classify_tag
else:
    from release_tag import classify_tag


def package(args):
    version = classify_tag(args.tag)["version"]
    published = datetime.fromisoformat(args.published_at.replace("Z", "+00:00"))
    if published.tzinfo is None:
        raise ValueError("--published-at requires a time zone")
    config = json.loads((args.build_dir / "flasher_args.json").read_bytes())
    chip = config["extra_esptool_args"]["chip"]
    if chip != "esp32c5":
        raise ValueError(f"Expected esp32c5, got {chip!r}")
    settings = config["flash_settings"]
    files = {}
    parts = []
    for role, offset in (("bootloader", 0x2000), ("partition-table", 0x8000), ("app", 0x10000)):
        entry = config[role]
        if int(entry["offset"], 16) != offset or config["flash_files"].get(entry["offset"]) != entry["file"]:
            raise ValueError(f"Unexpected {role} offset or file in flasher_args.json")
        path = args.build_dir / entry["file"]
        if (not path.resolve().is_relative_to(args.build_dir.resolve()) or path.suffix.lower() != ".bin"
                or path.name.lower() == "merged.bin" or path.name.casefold() in (name.casefold() for name in files)):
            raise ValueError(f"Invalid partition filename for {role}: {path}")
        data = path.read_bytes()
        files[path.name] = data
        parts.append({
            "name": role, "file": path.name, "offset": hex(offset),
            "size": len(data), "sha256": hashlib.sha256(data).hexdigest(),
        })
    manifest = {
        "schemaVersion": 1, "version": version, "tag": args.tag,
        "chip": chip, "publishedAt": published.astimezone(timezone.utc).isoformat().replace("+00:00", "Z"),
        "releaseUrl": args.release_url,
        "flashSettings": {
            "flashMode": settings["flash_mode"], "flashFreq": settings["flash_freq"],
            "flashSize": settings["flash_size"],
        },
        "parts": parts,
    }
    if args.host_file:
        data = args.host_file.read_bytes()
        manifest["host"] = {
            "windowsAmd64Url": args.host_url, "fileName": args.host_file.name,
            "size": len(data), "sha256": hashlib.sha256(data).hexdigest(),
        }
    files["manifest.json"] = (json.dumps(manifest, indent=2) + "\n").encode("utf-8")

    args.output_dir.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=args.output_dir) as temp:
        stage = Path(temp)
        firmware = stage / "firmware"
        firmware.mkdir()
        archive_path = stage / f"esp32-airdrop-firmware-{args.tag}.zip"
        with zipfile.ZipFile(archive_path, "w", compression=zipfile.ZIP_DEFLATED) as archive:
            for name, data in files.items():
                (firmware / name).write_bytes(data)
                archive.writestr(name, data)
        target = args.output_dir / "firmware"
        previous = stage / "previous"
        lock = args.output_dir / ".package-in-progress"
        lock.mkdir()
        try:
            if target.exists():
                target.rename(previous)
            try:
                firmware.rename(target)
                archive_path.replace(args.output_dir / archive_path.name)
            except OSError:
                if target.exists():
                    target.rename(firmware)
                if previous.exists():
                    previous.rename(target)
                raise
        finally:
            lock.rmdir()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--build-dir", required=True, type=Path)
    parser.add_argument("--output-dir", required=True, type=Path, help="Destination for ZIP and replaced firmware/ tree")
    parser.add_argument("--tag", required=True)
    parser.add_argument("--published-at", required=True)
    parser.add_argument("--release-url", required=True)
    parser.add_argument("--host-file", type=Path, help="Release Windows executable")
    parser.add_argument("--host-url", help="Direct Release download URL of the Windows executable")
    args = parser.parse_args()
    if bool(args.host_file) != bool(args.host_url):
        parser.error("--host-file and --host-url must be supplied together")
    try:
        package(args)
    except (KeyError, OSError, ValueError) as error:
        parser.exit(1, f"Cannot package firmware: {error}\n")


if __name__ == "__main__":
    main()

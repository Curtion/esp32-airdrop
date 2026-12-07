"""Shared release tag validation for packaging and Pages deployment."""
import re


def classify_tag(tag):
    number = r"(?:0|[1-9][0-9]*)"
    identifiers = r"[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*"
    match = re.fullmatch(rf"v{number}\.{number}\.{number}(?:-({identifiers}))?(?:\+{identifiers})?", tag)
    if not match:
        raise ValueError(f"Invalid semantic version tag: {tag!r}")
    prerelease = match[1]
    if prerelease and any(part.isdigit() and len(part) > 1 and part.startswith("0")
                          for part in prerelease.split(".")):
        raise ValueError(f"Invalid numeric prerelease identifier: {tag!r}")
    return {"version": tag[1:], "prerelease": bool(prerelease), "syncFirmware": not prerelease and "+" not in tag}

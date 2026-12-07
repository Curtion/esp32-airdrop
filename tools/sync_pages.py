"""Publish one directory of the gh-pages site as a single root commit."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile

if __package__:
    from .release_tag import classify_tag
else:
    from release_tag import classify_tag


BRANCH = "refs/heads/gh-pages"


def git(*args, **options):
    return subprocess.run(
        ["git", *args], check=True, stdout=subprocess.PIPE, text=True, **options
    ).stdout.strip()


def stable_version(manifest):
    release = classify_tag(manifest["tag"])
    if release["version"] != manifest["version"]:
        raise ValueError("Firmware manifest tag and version differ")
    if release["syncFirmware"]:
        return tuple(map(int, release["version"].split(".")))
    return None


def can_publish_firmware(source, previous):
    manifest = source / "manifest.json"
    has_published = previous and git("ls-tree", "--full-tree", previous, "--", "firmware/manifest.json")
    if not manifest.exists() and not has_published:
        return True  # A directory sync without release metadata on either side.
    candidate = stable_version(json.loads(manifest.read_bytes()))
    if candidate is None:
        return False
    if not has_published:
        return True
    deployed = stable_version(json.loads(git("show", f"{previous}:firmware/manifest.json")))
    return deployed is None or candidate >= deployed


def publish(role, source, remote):
    git_dir = git("rev-parse", "--absolute-git-dir")
    # Git resolves relative local URLs from the checkout root. CLI paths start in the caller's directory.
    remote_path = Path(remote)
    if not remote_path.is_absolute() and remote_path.is_dir() and remote not in git("remote").splitlines():
        remote = str(remote_path.resolve())
    refs = git("ls-remote", "--refs", remote, BRANCH)
    previous = refs.split()[0] if refs else ""
    if previous:
        git("fetch", "--no-tags", "--no-write-fetch-head", remote, previous)
    if role == "firmware" and not can_publish_firmware(source, previous):
        return False
    with tempfile.TemporaryDirectory() as temp:
        # Use a private index. The caller can deploy from a checkout with staged changes.
        env = dict(os.environ, GIT_DIR=git_dir, GIT_WORK_TREE=str(source),
                   GIT_INDEX_FILE=str(Path(temp) / "index"))

        def index(*args):
            return git(*args, cwd=source, env=env)

        if role == "web":
            index("-c", "core.autocrlf=false", "add", "-f", "--all", "--", ".", ":(exclude)firmware")
            if previous and git("ls-tree", "--full-tree", previous, "--", "firmware"):
                index("read-tree", "--prefix=firmware/", f"{previous}:firmware")
        else:
            index("-c", "core.autocrlf=false", "add", "-f", "--all", "--", ".")
            firmware_tree = index("write-tree")
            if previous:
                index("read-tree", previous)
                index("rm", "-rf", "--cached", "--ignore-unmatch", "--", "firmware")
            else:
                index("read-tree", "--empty")
            index("read-tree", "--prefix=firmware/", firmware_tree)
        empty = git("hash-object", "-w", "--stdin", input="")
        index("update-index", "--add", "--cacheinfo", f"100644,{empty},.nojekyll")
        tree = index("write-tree")
        commit = git("-c", "user.name=github-actions[bot]",
                     "-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
                     "commit-tree", tree, "-m", f"Publish {role}")
        git("push", f"--force-with-lease={BRANCH}:{previous}", remote, f"{commit}:{BRANCH}")
    return True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="role", required=True)
    commands.add_parser("tag", help="Print release version and deployment flags as JSON").add_argument("tag")
    for role in ("web", "firmware"):
        publish_parser = commands.add_parser(role, help=f"Publish the {role} directory")
        publish_parser.add_argument("source", type=Path)
        publish_parser.add_argument("--remote", default="origin")
    args = parser.parse_args()
    try:
        if args.role == "tag":
            print(json.dumps(classify_tag(args.tag)))
        else:
            updated = publish(args.role, args.source.resolve(), args.remote)
            print("published" if updated else "skipped")
    except (KeyError, OSError, ValueError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"Cannot publish gh-pages: {error}\n")


if __name__ == "__main__":
    main()

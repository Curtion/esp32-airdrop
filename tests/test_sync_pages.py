import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / "tools" / "sync_pages.py"


class SyncPagesTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name)
        self.repo = self.base / "work"
        self.remote = self.base / "origin.git"
        self.web = self.base / "web"
        self.web.mkdir()
        self.git("init", "--bare", self.remote)
        self.git("init", self.repo)
        self.git("-C", self.repo, "remote", "add", "origin", self.remote)

    def git(self, *args):
        return subprocess.check_output(["git", *args], stderr=subprocess.PIPE)

    def sync(self, *args, cwd=None):
        result = subprocess.run([sys.executable, SCRIPT, *args], cwd=cwd or self.repo, capture_output=True)
        self.assertEqual(result.returncode, 0, result.stderr.decode(errors="replace"))
        return result.stdout

    def assert_published(self, files):
        def remote(*args):
            return self.git("--git-dir", self.remote, *args)
        self.assertEqual(remote("rev-list", "--count", "gh-pages").strip(), b"1")
        paths = remote("ls-tree", "-r", "--name-only", "gh-pages").decode().splitlines()
        expected = {".nojekyll": b"", **files}
        self.assertCountEqual(paths, expected)
        for name, data in expected.items():
            self.assertEqual(remote("show", "gh-pages:" + name), data)

    def test_web_first_publish_starts_new_branch_with_nojekyll(self):
        (self.web / "index.html").write_bytes(b"page\r\n")
        self.sync("web", self.web)
        self.assert_published({"index.html": b"page\r\n"})

    def test_deploy_from_checkout_subdirectory_preserves_firmware_at_site_root(self):
        web_dir = self.repo / "web"
        (web_dir / "dist").mkdir(parents=True)
        (web_dir / "dist/index.html").write_bytes(b"site")
        (web_dir / "firmware").mkdir()
        (web_dir / "firmware/app.bin").write_bytes(b"application")
        self.sync("firmware", "firmware", "--remote", "../../origin.git", cwd=web_dir)
        self.assert_published({"firmware/app.bin": b"application"})
        self.sync("web", "dist", "--remote", "../../origin.git", cwd=web_dir)
        self.assert_published({"index.html": b"site", "firmware/app.bin": b"application"})

    def test_alternating_deploys_replace_only_the_owned_side_in_single_commit(self):
        site = {"index.html": b"first", "assets/stale.js": b"old"}
        (self.web / "assets").mkdir()
        for name, data in site.items():
            (self.web / name).write_bytes(data)
        self.sync("web", self.web)
        self.assert_published(site)

        firmware = self.base / "firmware"
        firmware.mkdir()
        (firmware / "old.bin").write_bytes(bytes(range(256)))
        self.sync("firmware", firmware)
        self.assert_published({**site, "firmware/old.bin": bytes(range(256))})

        (self.web / "assets/stale.js").unlink()
        (self.web / "index.html").write_bytes(b"next")
        (self.web / "firmware").mkdir()
        (self.web / "firmware/old.bin").write_bytes(b"unrelated build output")
        self.sync("web", self.web)
        self.assert_published({"index.html": b"next", "firmware/old.bin": bytes(range(256))})

        (firmware / "old.bin").unlink()
        (firmware / "new.bin").write_bytes(b"new")
        self.sync("firmware", firmware)
        self.assert_published({"index.html": b"next", "firmware/new.bin": b"new"})

    def test_tag_classification_for_release_and_pages_jobs(self):
        for version, prerelease, stable in (
            ("0.2.0", False, True), ("0.2.0-rc.1", True, False), ("0.2.0-beta.2", True, False),
            ("1.0.0+ci.7", False, False), ("1.0.0-rc.1+ci.7", True, False),
        ):
            with self.subTest(version=version):
                self.assertEqual(json.loads(self.sync("tag", "v" + version)), {
                    "version": version, "prerelease": prerelease, "syncFirmware": stable,
                })

    def test_firmware_completion_out_of_order_never_downgrades_and_same_version_can_retry(self):
        firmware = self.base / "firmware"
        firmware.mkdir()

        def deploy(version, data):
            manifest = json.dumps({"version": version, "tag": "v" + version}).encode()
            (firmware / "manifest.json").write_bytes(manifest)
            (firmware / "app.bin").write_bytes(data)
            self.sync("firmware", firmware)
            return {"firmware/manifest.json": manifest, "firmware/app.bin": data}

        deploy("1.9.9", b"first")
        latest = deploy("1.10.0", b"newer")
        self.assert_published(latest)
        published = self.git("--git-dir", self.remote, "rev-parse", "gh-pages")
        for version in ("1.9.10", "2.0.0-rc.1", "2.0.0+ci.7"):
            deploy(version, b"outside the current stable channel")
            self.assertEqual(self.git("--git-dir", self.remote, "rev-parse", "gh-pages"), published)
        self.assert_published(latest)
        self.assert_published(deploy("1.10.0", b"retried"))

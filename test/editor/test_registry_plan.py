import hashlib
import json
import runpy
import tempfile
import unittest
from pathlib import Path
from zipfile import ZipFile


ROOT = Path(__file__).resolve().parents[2]
planner = runpy.run_path(str(ROOT / "scripts/plan-editor-registry.py"))
TARGETS = planner["TARGETS"]
EDITOR = {"publisher": "loadwise", "name": "loadwise"}


class RegistryPlanTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.directory = Path(scratch.name)

    def asset(self, target, version, prerelease=False, declared_target=None):
        filename = self.directory / f"loadwise-{version}-{target}.vsix"
        with ZipFile(filename, "w") as archive:
            archive.writestr("extension/package.json", json.dumps({
                **EDITOR, "version": version, "engines": {"vscode": "^1.101.0"},
            }))
            marker = (
                f'<Property Id="{planner["PRE_RELEASE_ID"]}" Value="true"/>'
                if prerelease else ""
            )
            archive.writestr(
                "extension.vsixmanifest",
                f'<PackageManifest xmlns="http://schemas.microsoft.com/developer/vsx-schema/2011">'
                f'<Metadata><Identity Publisher="{EDITOR["publisher"]}" Id="{EDITOR["name"]}" '
                f'Version="{version}" TargetPlatform="{declared_target or target}"/>'
                f'<Properties>{marker}</Properties></Metadata></PackageManifest>',
            )
        payload = filename.read_bytes()
        return {"name": filename.name, "digest": "sha256:" + hashlib.sha256(payload).hexdigest(), "size": len(payload)}

    def release(self, version="0.8.0", prerelease=False):
        return {
            "tagName": "v" + version, "isPrerelease": prerelease,
            "assets": [self.asset(target, version, prerelease) for target in reversed(TARGETS)],
        }

    def test_all_targets_and_repeatable_plan(self):
        release = self.release()
        plan = planner["make_plan"](release, self.directory, EDITOR, "stable")
        self.assertEqual(plan["extension"], "loadwise.loadwise")
        self.assertEqual([asset["target"] for asset in plan["assets"]], list(TARGETS))
        self.assertEqual(plan, planner["make_plan"](release, self.directory, EDITOR, "stable"))

    def test_missing_release_asset_and_wrong_digest(self):
        release = self.release()
        release["assets"].pop()
        with self.assertRaisesRegex(ValueError, "six editor targets"):
            planner["make_plan"](release, self.directory, EDITOR, "stable")
        release = self.release()
        release["assets"][0]["digest"] = "sha256:" + "0" * 64
        with self.assertRaisesRegex(ValueError, "digest does not match"):
            planner["make_plan"](release, self.directory, EDITOR, "stable")

    def test_target_is_verified_inside_the_archive(self):
        release = self.release()
        release["assets"][-1] = self.asset(TARGETS[0], "0.8.0", declared_target=TARGETS[1])
        with self.assertRaisesRegex(ValueError, "VSIX identity, version or target"):
            planner["make_plan"](release, self.directory, EDITOR, "stable")

    def test_pre_release_requires_both_flags_and_a_numeric_version(self):
        release = self.release("0.9.0", prerelease=True)
        with self.assertRaisesRegex(ValueError, "release flag"):
            planner["make_plan"](release, self.directory, EDITOR, "stable")
        plan = planner["make_plan"](release, self.directory, EDITOR, "pre-release")
        self.assertEqual(plan["channel"], "pre-release")
        release["assets"][-1] = self.asset(TARGETS[0], "0.9.0")
        with self.assertRaisesRegex(ValueError, "pre-release marker"):
            planner["make_plan"](release, self.directory, EDITOR, "pre-release")
        release["tagName"] = "v0.9.0-rc.1"
        with self.assertRaisesRegex(ValueError, "numeric editor release"):
            planner["make_plan"](release, self.directory, EDITOR, "pre-release")


if __name__ == "__main__":
    unittest.main()

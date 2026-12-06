import io
import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import print_chain as pc


class GuardTests(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)
        self.work = self.dir / "work" / "01ABC"
        self.work.mkdir(parents=True)

    def call(self, tool, tool_input):
        err = io.StringIO()
        code = pc.guard(io.StringIO(json.dumps({"tool_name": tool, "cwd": str(self.work), "tool_input": tool_input})), err)
        return code

    def test_paths_must_stay_in_the_work_folder(self):
        ok = [
            ("open", {"path": "models/a/a.sc"}),
            ("open", {"path": str(self.work / "models" / "a" / "a.sc")}),
            ("save", {}),
            ("export", {"path": "export/a.3mf", "format": "3mf"}),
            ("set_parameter", {"name": "pitch", "value": 26}),
            ("measure", {}),
        ]
        for name, tool_input in ok:
            self.assertEqual(self.call(pc.PREFIX + name, tool_input), 0, (name, tool_input))
        bad = [
            ("open", {"path": str(self.dir / "models" / "a.sc")}),
            ("open", {"path": "../other/a.sc"}),
            ("save", {"path": "models/../../x.sc"}),
            ("export", {"path": "C:/Users/x.3mf" if os.name == "nt" else "/tmp/x.3mf"}),
            ("export", {"path": "Y:x.3mf" if os.name == "nt" else "/x.3mf"}),  # drive-relative on Windows
            ("open", {"nested": {"file_path": "../../x.sc"}}),
            ("open", {"paths": ["models/a.sc", "../x.sc"]}),
            ("batch", {}),  # not in the list
            ("execute", {"command": "x"}),
            ("new_design", {}),
        ]
        for name, tool_input in bad:
            self.assertEqual(self.call(pc.PREFIX + name, tool_input), 2, (name, tool_input))

    def test_other_tools_and_broken_input(self):
        self.assertEqual(self.call("Read", {"file_path": "C:/x"}), 0)  # not ours: --restricted confines it
        self.assertEqual(pc.guard(io.StringIO("not json"), io.StringIO()), 2)
        self.assertEqual(pc.guard(io.StringIO(json.dumps({"tool_name": pc.PREFIX + "open"})), io.StringIO()), 2)

    def test_guard_runs_as_a_process(self):
        chain = pc.Chain({"bambu": str(self.dir), "models": str(self.dir / "models"), "solidcraft": "sc.exe"})
        self.assertTrue(chain.guard_ok(self.work))
        self.assertFalse(pc.Chain({"bambu": "b", "models": "m", "solidcraft": "s"},
            run=lambda *a, **k: subprocess.CompletedProcess(a, 0, b"", b"")).guard_ok(self.work))


class WordTests(unittest.TestCase):
    def test_print_and_confirm_words(self):
        for text in ("工具掛けの穴の間隔を26にして刷って", "これを印刷して", "スライスだけして", "もう一個プリントして"):
            self.assertTrue(pc.is_print(text), text)
        for text in ("棚の寸法を計算して", "プリンターの調子はどう", "テストを直して"):
            self.assertFalse(pc.is_print(text), text)
        for text in ("送って", "送って。", " プリンターに送って ", "送信して！"):
            self.assertTrue(pc.is_confirm(text), text)
        for text in ("メールを送って", "送ってから刷って", "送らないで"):
            self.assertFalse(pc.is_confirm(text), text)


class ChainTests(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)
        self.bambu = self.dir / "bambu"
        (self.bambu / "profiles").mkdir(parents=True)
        for name in ("machine.json", "filament.json"):
            (self.bambu / "profiles" / name).write_text("{}")
        (self.bambu / "profiles" / "process.json").write_text(json.dumps({"wall_loops": "2", "layer_height": "0.2"}))
        self.models = self.dir / "models"
        self.calls = []

    def chain(self, run=None):
        return pc.Chain({"bambu": str(self.bambu), "models": str(self.models), "solidcraft": "sc.exe", "studio": "studio.exe"},
            run=run or self.fake)

    def fake(self, cmd, **kw):
        self.calls.append(cmd)
        if cmd[0] == "studio.exe":
            out = Path(cmd[cmd.index("--outputdir") + 1])
            (out / cmd[cmd.index("--export-3mf") + 1]).write_bytes(b"3mf")
            (out / "result.json").write_text(json.dumps({"return_code": 0, "sliced_plates": [
                {"total_predication": 3025, "filaments": [{"total_used_g": 15.71}]}]}))
        return subprocess.CompletedProcess(cmd, 0, b"", b"")

    def test_copy_models_takes_designs_only(self):
        (self.models / "hook-v1").mkdir(parents=True)
        (self.models / "hook-v1" / "hook-v1.sc").write_bytes(b"sc")
        (self.models / "hook-v1" / "report.md").write_text("r")
        (self.models / "hook-v1" / "hook-v1.stl").write_bytes(b"big")
        (self.models / "mesh-only").mkdir()
        (self.models / "mesh-only" / "a.3mf").write_bytes(b"x")
        (self.models / "bad name").mkdir()
        (self.models / "bad name" / "a.sc").write_bytes(b"x")
        dest = self.dir / "work" / "models"
        self.assertEqual(self.chain().copy_models(dest), ["hook-v1"])
        self.assertEqual(sorted(p.name for p in (dest / "hook-v1").iterdir()), ["hook-v1.sc", "report.md"])

    def test_run_files_allow_only_the_work_folder(self):
        work, state = self.dir / "work" / "01ABC", self.dir / "state"
        mcp, settings = self.chain().run_files(work, state)
        server = json.loads(mcp.read_text())["mcpServers"]
        self.assertEqual(list(server), ["solidcraft"])
        self.assertEqual(server["solidcraft"]["args"], ["mcp", "--allow-path", str(work)])
        hook = json.loads(settings.read_text())["hooks"]["PreToolUse"][0]
        self.assertEqual(hook["matcher"], pc.PREFIX + ".*")
        self.assertTrue(hook["hooks"][0]["command"].endswith('print_chain.py" guard'))
        self.assertFalse(pc.inside(mcp.resolve(), work.resolve()))

    def test_slice_keeps_orientation_and_reads_the_result(self):
        overrides = self.dir / "overrides.json"
        overrides.write_text(json.dumps({"wall_loops": "3", "brim_type": "outer_only"}))
        got = self.chain().slice(self.dir / "a.3mf", "cc-hook-v1-abc123", overrides, 300)
        self.assertEqual((got["minutes"], got["grams"], got["plates"]), (50, 15.7, 1))
        self.assertEqual(got["file"], self.bambu / "out" / "cc-hook-v1-abc123" / "cc-hook-v1-abc123.gcode.3mf")
        cmd = self.calls[0]
        self.assertIn("--arrange", cmd)
        self.assertNotIn("--orient", cmd)
        used = json.loads((self.bambu / "out" / "cc-hook-v1-abc123" / "process_override.json").read_text())
        self.assertEqual(used["wall_loops"], "3")
        overrides.write_text(json.dumps({"nozzle_temperature": "300"}))  # not a process key
        with self.assertRaises(pc.SliceError):
            self.chain().slice(self.dir / "a.3mf", "x", overrides, 300)
        failing = lambda cmd, **kw: subprocess.CompletedProcess(cmd, 0, b"", b"")  # no result.json
        with self.assertRaises(pc.SliceError):
            self.chain(failing).slice(self.dir / "a.3mf", "y", None, 300)

    def test_upload_only_for_a_sliced_file_and_reads_ok(self):
        out = self.bambu / "out" / "s"
        out.mkdir(parents=True)
        made = out / "s.gcode.3mf"
        made.write_bytes(b"x")
        other = self.dir / "elsewhere.gcode.3mf"
        other.write_bytes(b"x")

        def answer(text, code=0):
            return lambda cmd, **kw: (self.calls.append(cmd), subprocess.CompletedProcess(cmd, code, text.encode(), b""))[1]
        self.assertTrue(self.chain(answer("[plate]\nOK\nuploaded s.gcode.3mf: local=1 remote=1 OK\n")).upload(made))
        self.assertEqual(self.calls[-1][2:5], ["utf8", "bambu.py", "upload"])
        self.assertFalse(self.chain(answer("uploaded s.gcode.3mf: local=1 remote=0 SIZE MISMATCH")).upload(made))
        self.assertFalse(self.chain(answer("refused", 1)).upload(made))
        self.calls.clear()
        self.assertFalse(self.chain(answer("uploaded x OK")).upload(other))
        self.assertEqual(self.calls, [])  # never sent


if __name__ == "__main__":
    unittest.main()

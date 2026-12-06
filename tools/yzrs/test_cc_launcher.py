import json
import os
import shutil
import subprocess
import tempfile
import unittest
from datetime import datetime
from pathlib import Path
from unittest import mock

import cc_bridge
import cc_launcher as cl
import timeline_bridge as tb

NOW = datetime(2026, 12, 4, 22, 0, 0, tzinfo=tb.JST)


def claude_json(status, summary, code=0):
    return code, json.dumps({"type": "result", "is_error": False, "structured_output": {"status": status, "summary": summary}})


class LauncherTests(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)
        self.cfg = {"minutes": 20, "runs": 5, "poll": 30, "claude": "claude.exe", "model": None, "work": self.dir / "work"}
        self.calls = []
        self.reply = claude_json("done", "棚の寸法の計算")
        self.cc = tb.CCInbox(self.dir / "cc-bridge" / "inbox")
        self.signed_in = True

    def launcher(self, now=NOW):
        def run(args, cwd, stdin_text, seconds):
            self.calls.append((args, cwd, stdin_text, seconds))
            return self.reply
        return cl.Launcher(self.cfg, self.dir / "cc-bridge", self.dir / "state", self.dir / "drop", run, lambda: now,
            auth=lambda: self.signed_in)

    def ask(self, text, at=NOW):
        post = tb.make_post("user", "chat", text, at)
        self.cc.put(post)
        return post

    def drops(self):
        folder = self.dir / "drop"
        return [json.loads(p.read_text(encoding="utf-8"))["text"] for p in sorted(folder.iterdir())] if folder.is_dir() else []

    def test_one_request_runs_restricted_and_answers(self):
        launcher = self.launcher()
        self.assertEqual(launcher.once(), "idle")
        self.assertEqual(self.calls, [])
        post = self.ask("棚の寸法を計算して")
        self.ask("テストを直して", NOW.replace(minute=1))
        self.assertEqual(launcher.once(), "done")
        args, cwd, stdin_text, seconds = self.calls[0]
        self.assertEqual(Path(cwd), self.dir / "work" / post["id"])
        self.assertEqual(seconds, 20 * 60)
        self.assertIn("棚の寸法を計算して", stdin_text)
        self.assertNotIn("棚の寸法を計算して", " ".join(args))  # the request goes by stdin, not the command line
        for flag in ("-p", "--restricted", "--strict-mcp-config", "--no-session-persistence", "--disable-slash-commands"):
            self.assertIn(flag, args)
        self.assertEqual(args[args.index("--tools") + 1], "Read,Glob,Grep,Write,Edit")
        self.assertEqual(args[args.index("--permission-mode") + 1], "acceptEdits")
        self.assertEqual(args[args.index("--permission-prompts") + 1], "none")
        self.assertFalse(any("dangerously" in a or "bypass" in a.lower() for a in args))
        result = [json.loads(p.read_text(encoding="utf-8")) for p in self.cc.outbox.iterdir()]
        self.assertEqual([(r["id"], r["status"], r["text"]) for r in result], [(post["id"], "done", "棚の寸法の計算が終わりました")])
        self.assertEqual(cc_bridge.pending(self.cc.folder)[0][1]["text"], "テストを直して")  # one per run
        self.assertEqual(self.drops(), ["cc" + chr(0xFF1A) + "依頼に取りかかりました"])
        log = (self.dir / "state" / "launcher.log").read_text(encoding="utf-8")
        self.assertNotIn("棚", log)  # ids and status only

    def test_outcomes(self):
        cases = [
            ((None, ""), ("failed", "時間内の処理")),
            ((1, ""), ("failed", "依頼の処理")),
            ((0, "not json"), ("failed", "依頼の処理")),
            (claude_json("maybe", "x"), ("failed", "依頼の処理")),
            (claude_json("refused", "権限を広げる依頼のため。"), ("refused", "権限を広げる依頼のため")),
            (claude_json("done", "棚の寸法の計算が終わりました"), ("done", "棚の寸法の計算")),
            (claude_json("failed", "図面の読み取りができませんでした"), ("failed", "図面の読み取り")),
            (claude_json("done", "x" * 300), ("done", "x" * cl.SUMMARY_MAX)),
        ]
        for (code, out), want in cases:
            self.assertEqual(cl.outcome(code, out), want, out)

    def test_daily_cap_is_told_once_and_resets(self):
        self.cfg["runs"] = 2
        launcher = self.launcher()
        for i in range(4):
            self.ask(f"依頼{i}", NOW.replace(minute=i))
        self.assertEqual([launcher.once() for _ in range(4)], ["done", "done", "capped", "capped"])
        self.assertEqual(len(self.calls), 2)
        told = [t for t in self.drops() if "上限" in t]
        self.assertEqual(len(told), 1)
        tomorrow = self.launcher(NOW.replace(day=5))
        self.assertEqual(tomorrow.once(), "done")

    def test_no_run_without_the_subscription_login(self):
        self.signed_in = False
        launcher = self.launcher()
        self.ask("棚の寸法を計算して")
        self.assertEqual([launcher.once(), launcher.once()], ["auth", "auth"])
        self.assertEqual(self.calls, [])
        self.assertEqual(len(cc_bridge.pending(self.cc.folder)), 1)  # the request waits
        self.assertEqual([t for t in self.drops() if "サブスク" in t], ["cc" + chr(0xFF1A) + "サブスクのログインが確認できないため、自動処理を止めています"])
        self.signed_in = True
        self.assertEqual(launcher.once(), "done")

    def test_subscription_check_and_child_env(self):
        def fake(status):
            return lambda *a, **k: subprocess.CompletedProcess(a, 0, json.dumps(status).encode(), b"")
        good = {"loggedIn": True, "authMethod": "claude.ai", "apiProvider": "firstParty", "subscriptionType": "pro"}
        self.assertTrue(cl.subscription_ok("claude", fake(good)))
        for bad in ({**good, "authMethod": "api_key"}, {**good, "apiProvider": "bedrock"}, {**good, "loggedIn": False}, []):
            self.assertFalse(cl.subscription_ok("claude", fake(bad)))
        self.assertFalse(cl.subscription_ok("claude", lambda *a, **k: subprocess.CompletedProcess(a, 1, b"oops", b"")))
        with mock.patch.dict(os.environ, {"ANTHROPIC_API_KEY": "k", "ANTHROPIC_BASE_URL": "u", "CLAUDE_CODE_USE_BEDROCK": "1",
                "CLAUDECODE": "1", "PATH": os.environ.get("PATH", "")}):
            env = cl.child_env()
        self.assertFalse([k for k in env if k.startswith("ANTHROPIC_") or k in cl.DROPPED_ENV])
        self.assertIn("PATH", env)

    def test_request_answered_by_hand_meanwhile(self):
        launcher = self.launcher()
        post = self.ask("棚の寸法を計算して")

        def run(args, cwd, stdin_text, seconds):
            cc_bridge.answer(self.cc.folder, self.cc.outbox, post["id"], "done", "手で", NOW)
            return self.reply
        launcher.run = run
        self.assertEqual(launcher.once(), "gone")
        self.assertEqual(len(list(self.cc.outbox.iterdir())), 1)

    def test_model_is_explicit_and_only_from_the_list(self):
        path = self.dir / "cc-launcher.json"
        cases = [
            ({}, "claude-opus-5-5", False),  # no setting: the model used so far, named explicitly
            ({"model": "claude-sonnet-5-5"}, "claude-sonnet-5-5", False),
            ({"model": "claude-opus-5-5"}, "claude-opus-5-5", False),
            ({"model": "claude-haiku-5-5"}, "claude-opus-5-5", True),  # not in the list: default, logged
            ({"model": ""}, "claude-opus-5-5", True),
            ({"model": ["x"]}, "claude-opus-5-5", True),
        ]
        for extra, want, rejected in cases:
            path.write_text(json.dumps({"claude": "c.exe", **extra}))
            cfg = cl.load_config(path)
            self.assertEqual((cfg["model"], cfg["model_rejected"]), (want, rejected), extra)
            args = cl.command(cfg)
            self.assertEqual(args[args.index("--model") + 1], want)
        self.assertEqual(args.count("--model"), 1)

    def test_config_only_tightens_and_work_is_apart(self):
        path = self.dir / "cc-launcher.json"
        path.write_text(json.dumps({"timeout_minutes": 60, "daily_max": 9, "claude": "c.exe", "work": str(self.dir / "w")}))
        cfg = cl.load_config(path)
        self.assertEqual((cfg["minutes"], cfg["runs"]), (20, 5))
        path.write_text(json.dumps({"timeout_minutes": 5, "daily_max": 2, "claude": "c.exe"}))
        cfg = cl.load_config(path)
        self.assertEqual((cfg["minutes"], cfg["runs"]), (5, 2))
        for bad in ({"daily_max": -1}, {"timeout_minutes": "20"}, {"daily_max": True}):
            path.write_text(json.dumps({"claude": "c.exe", **bad}))
            with self.assertRaises(ValueError):
                cl.load_config(path)
        self.cfg["work"] = self.dir  # the work folder would hold the state and the bridge folders
        with self.assertRaises(ValueError):
            self.launcher()

    def test_lock_allows_one_launcher(self):
        first, second = cl.Lock(self.dir / "l.lock"), cl.Lock(self.dir / "l.lock")
        self.assertTrue(first.acquire())
        self.assertFalse(second.acquire())  # a second open of the lock file is refused while held
        first.release()
        self.assertTrue(second.acquire())
        second.release()


class FakeChain:
    """Stands in for print_chain.Chain: no slicer, no printer."""

    def __init__(self, base):
        self.base = base
        self.runs, self.uploads = 3, 3
        self.guard = True
        self.check_ok = True
        self.sent = []
        self.sliced = []

    def guard_ok(self, folder):
        return self.guard

    def copy_models(self, dest):
        (dest / "hook-v1").mkdir(parents=True, exist_ok=True)
        (dest / "hook-v1" / "hook-v1.sc").write_bytes(b"sc")
        return ["hook-v1"]

    def run_files(self, folder, state):
        state.mkdir(parents=True, exist_ok=True)
        return state / "print-mcp.json", state / "print-settings.json"

    def overrides(self, model):
        return None

    def slice(self, src, stem, overrides, seconds):
        out = self.base / "bambu" / "out" / stem
        out.mkdir(parents=True, exist_ok=True)
        (out / (stem + ".gcode.3mf")).write_bytes(src.read_bytes())
        self.sliced.append(stem)
        return {"file": out / (stem + ".gcode.3mf"), "minutes": 50, "grams": 15.7, "plates": 1}

    def check(self, path):
        return self.check_ok

    def produced(self, path):
        return Path(path).is_file() and (self.base / "bambu" / "out") in Path(path).parents

    def upload(self, path):
        self.sent.append(Path(path).name)
        return True


def print_json(status, summary, model="hook-v1", file="export/hook-v1.3mf"):
    return 0, json.dumps({"structured_output": {"status": status, "summary": summary, "model": model, "file": file}})


class PrintChainTests(LauncherTests):
    def setUp(self):
        super().setUp()
        self.chain = FakeChain(self.dir)
        self.clock = [NOW]
        self.export = True

    def launcher(self, now=None):
        def run(args, cwd, stdin_text, seconds):
            self.calls.append((args, cwd, stdin_text, seconds))
            if self.export and "--mcp-config" in args:
                (Path(cwd) / "export").mkdir(exist_ok=True)
                (Path(cwd) / "export" / "hook-v1.3mf").write_bytes(b"3mf")
            return self.reply
        return cl.Launcher(self.cfg, self.dir / "cc-bridge", self.dir / "state", self.dir / "drop", run,
            lambda: now or self.clock[0], auth=lambda: self.signed_in, chain=self.chain)

    def ask(self, text, at=NOW, turn="ptt", source="voice"):
        post = tb.make_post("user", "chat", text, at)
        self.cc.put(post, source=source, turn=turn)
        return post

    def results(self):
        return [json.loads(p.read_text(encoding="utf-8")) for p in sorted(self.cc.outbox.iterdir())]

    def test_print_request_gets_solidcraft_and_waits_for_f8(self):
        self.reply = print_json("done", "穴の間隔を 26mm にした工具掛け")
        launcher = self.launcher()
        post = self.ask("工具掛けの穴の間隔を26にして刷って")
        self.assertEqual(launcher.once(), "done")
        args, cwd, _, seconds = self.calls[0]
        self.assertEqual(args[args.index("--allowedTools") + 1], ",".join(cl.print_chain.ALLOWED_TOOLS))
        self.assertNotIn("mcp__solidcraft__batch", args[args.index("--allowedTools") + 1])
        self.assertNotIn("mcp__solidcraft__execute", args[args.index("--allowedTools") + 1])
        for flag in ("--restricted", "--strict-mcp-config", "--settings", "--mcp-config"):
            self.assertIn(flag, args)
        self.assertEqual(args[args.index("--tools") + 1], "Read,Glob,Grep,Write,Edit")
        self.assertEqual(seconds, 20 * 60 - cl.SLICE_SECONDS)
        self.assertEqual(json.loads(args[args.index("--json-schema") + 1]), cl.PRINT_SCHEMA)
        stem = "cc-hook-v1-" + post["id"][-6:].lower()
        self.assertEqual(self.chain.sliced, [stem])
        self.assertEqual(self.results()[0]["text"], "穴の間隔を 26mm にした工具掛けの準備（50 分、15.7g）が終わりました")
        self.assertIn("F8", self.drops()[-1])
        self.assertEqual(self.chain.sent, [])  # nothing goes to the printer yet
        confirm = self.ask("送って", NOW.replace(minute=3))
        self.assertEqual(launcher.once(), "done")
        self.assertEqual(self.chain.sent, [stem + ".gcode.3mf"])
        self.assertEqual(len(self.calls), 1)  # the confirmation ran no cc
        self.assertEqual(self.results()[-1]["id"], confirm["id"])
        self.assertIn("本体の画面", self.drops()[-1])
        self.ask("送って", NOW.replace(minute=4))  # one confirmation, one file
        self.assertEqual(launcher.once(), "refused")
        self.assertEqual(len(self.chain.sent), 1)
        log = (self.dir / "state" / "launcher.log").read_text(encoding="utf-8")
        self.assertNotIn("工具", log)

    def test_wake_turn_cannot_confirm_and_confirmation_expires(self):
        self.reply = print_json("done", "工具掛け")
        launcher = self.launcher()
        self.ask("工具掛けを刷って")
        launcher.once()
        self.ask("送って", NOW.replace(minute=1), turn="wake")
        self.assertEqual(launcher.once(), "refused")
        self.assertIn("呼びかけ", self.results()[-1]["text"])
        self.ask("送って", NOW.replace(minute=2), turn=None, source="vault")
        self.assertEqual(launcher.once(), "refused")
        self.assertEqual(self.chain.sent, [])
        self.clock[0] = NOW.replace(minute=11)  # 10 minutes have passed
        self.ask("送って", NOW.replace(minute=11))
        self.assertEqual(launcher.once(), "refused")
        self.assertIn("無いため", self.results()[-1]["text"])
        self.assertEqual(self.chain.sent, [])

    def test_failed_check_bad_export_and_refusal_send_nothing(self):
        self.cfg["runs"], self.chain.runs = 9, 9  # more cases than the real daily caps
        launcher = self.launcher()
        self.reply = print_json("done", "工具掛け")
        self.chain.check_ok = False
        self.ask("工具掛けを刷って")
        self.assertEqual(launcher.once(), "refused")
        self.assertIn("検査", self.results()[-1]["text"])
        self.chain.check_ok = True
        for model, file in (("other", "export/hook-v1.3mf"), ("hook-v1", "../x.3mf"), ("hook-v1", "export/missing.3mf")):
            self.reply = print_json("done", "工具掛け", model, file)
            self.ask("工具掛けを刷って", NOW.replace(minute=len(self.results())))
            self.assertEqual(launcher.once(), "failed", (model, file))
        self.reply = print_json("refused", "新しい形を作る依頼のため", "", "")
        self.ask("新しい箱を設計して刷って", NOW.replace(minute=9))
        self.assertEqual(launcher.once(), "refused")
        self.ask("送って", NOW.replace(minute=10))
        self.assertEqual(launcher.once(), "refused")
        self.assertEqual(self.chain.sent, [])

    def test_guard_must_work_and_print_runs_are_capped(self):
        launcher = self.launcher()
        self.chain.guard = False
        self.ask("工具掛けを刷って")
        self.assertEqual(launcher.once(), "failed")
        self.assertEqual(self.calls, [])  # cc never started without the guard
        self.chain.guard = True
        self.reply = print_json("done", "工具掛け")
        self.chain.runs = 2
        for i in range(3):
            self.ask("工具掛けを刷って", NOW.replace(minute=1 + i))
        self.assertEqual([launcher.once() for _ in range(3)], ["done", "refused", "refused"])
        self.assertIn("上限", self.results()[-1]["text"])
        self.reply = claude_json("done", "棚の寸法の計算")
        self.ask("棚の寸法を計算して", NOW.replace(minute=8))
        self.assertEqual(launcher.once(), "done")  # other requests still run
        self.assertNotIn("--mcp-config", self.calls[-1][0])

    def test_plain_requests_and_config(self):
        launcher = self.launcher()
        self.ask("棚の寸法を計算して")
        self.assertEqual(launcher.once(), "done")
        args = self.calls[0][0]
        self.assertNotIn("--mcp-config", args)
        self.assertNotIn("--allowedTools", args)
        path = self.dir / "cc-launcher.json"
        path.write_text(json.dumps({"claude": "c.exe"}))
        self.assertIsNone(cl.load_config(path)["print"])  # off unless configured
        chain = {"bambu": "b", "models": "m", "solidcraft": "s.exe"}
        path.write_text(json.dumps({"claude": "c.exe", "print": chain, "print_daily_max": 9, "upload_daily_max": 1}))
        cfg = cl.load_config(path)
        self.assertEqual((cfg["print"]["runs"], cfg["print"]["uploads"]), (3, 1))
        for bad in ({"bambu": "b"}, [], {**chain, "studio": 3}):
            path.write_text(json.dumps({"claude": "c.exe", "print": bad}))
            with self.assertRaises(ValueError):
                cl.load_config(path)


if __name__ == "__main__":
    unittest.main()

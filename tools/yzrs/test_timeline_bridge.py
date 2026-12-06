import contextlib
import io
import json
import shutil
import subprocess
import tempfile
import unittest
from datetime import datetime, timedelta
from pathlib import Path

import cc_bridge
import timeline_bridge as tb

NOW = datetime(2026, 12, 4, 21, 5, 0, tzinfo=tb.JST)


def git(cwd, *args):
    return subprocess.run(["git", *args], cwd=cwd, capture_output=True, check=True)


class RoutingTests(unittest.TestCase):
    def test_keyword_table_and_delimiters(self):
        cases = {
            "ミューズ、明日の予定を教えて": ("muse", "chat", "明日の予定を教えて"),
            "みゅーず。おはよう": ("muse", "chat", "おはよう"),
            "Muse, hello": ("muse", "chat", "hello"),
            "ﾐｭｰｽﾞ、半角でも": ("muse", "chat", "半角でも"),
            "クロード、テストを直して": ("cc", None, "テストを直して"),
            "Claude、監査して": ("cc", None, "監査して"),
            "くろーど 棚の寸法": ("cc", None, "棚の寸法"),
            "メモ、棚は300mm": ("memo", None, "棚は300mm"),
            "めも。ねじはM4": ("memo", None, "ねじはM4"),
            "リマインド、8時に薬": ("muse", "reminder", "8時に薬"),
            "予定、金曜に打ち合わせ": ("muse", "schedule", "金曜に打ち合わせ"),
            "よてい、土曜は休み": ("muse", "schedule", "土曜は休み"),
        }
        for text, want in cases.items():
            self.assertEqual(tb.route(text), want, text)

    def test_no_keyword_is_pasted_unchanged(self):
        for text in ("メモリを増やしたい", "予定通りに進んだ", "ミューズ", "メモ、", "今日はいい天気",
                "クロードさんに聞く", "めもりー"):
            dest, hint, body = tb.route(text)
            self.assertEqual((dest, hint, body), ("paste", None, text.strip()), text)


class TimelineTests(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)

    def test_schema_and_ulid(self):
        post = tb.make_post("user", "memo", "本文", NOW)
        self.assertEqual(post["ts"], "2026-12-04T21:05:00+09:00")
        self.assertTrue(tb.valid_post(post))
        ids = [tb.new_ulid(NOW.timestamp() + i) for i in range(5)]
        self.assertEqual(ids, sorted(ids))
        self.assertTrue(all(tb.ULID.fullmatch(i) for i in ids))
        long = tb.make_post("muse", "chat", "あ" * 2500, NOW)
        self.assertEqual(len(long["text"]), 2000)
        self.assertTrue(long["text"].endswith("…"))
        for bad in (dict(post, extra=1), dict(post, kind="event"), dict(post, ts="2026-12-04 21:05"),
                dict(post, id="x"), dict(post, text=""), dict(post, **{"from": "muse", "kind": "memo"})):
            self.assertFalse(tb.valid_post(bad))

    def test_jsonl_survives_restart_and_day_file(self):
        t = tb.Timeline(self.dir)
        first = tb.make_post("user", "chat", "一件目", NOW)
        second = tb.make_post("muse", "chat", "二件目\n改行あり", NOW + timedelta(minutes=1))
        t.append(first)
        t.append(second)
        raw = (self.dir / "timeline-2026-12.jsonl").read_bytes()
        self.assertFalse(raw.startswith(b"\xef\xbb\xbf"))
        self.assertNotIn(b"\r\n", raw)
        self.assertEqual(raw.count(b"\n"), 2)
        again = tb.Timeline(self.dir)  # a restarted bridge reads the same record
        self.assertEqual([p["id"] for p in again.recent()], [second["id"], first["id"]])
        md = (self.dir / "timeline-2026-12-04.md").read_text(encoding="utf-8")
        self.assertIn("21:05 や印: 一件目", md)
        self.assertIn("21:06 Muse: 二件目", md)

    def test_sync_is_newest_first_and_bounded(self):
        t = tb.Timeline(self.dir)
        for i in range(60):
            t.append(tb.make_post("muse", "chat", "長" * 1500, NOW + timedelta(minutes=i)))
        sync = t.recent()
        self.assertLessEqual(len(sync), tb.MAX_POSTS)
        self.assertLessEqual(len(tb.dumps(sync).encode("utf-8")), tb.MAX_SYNC)
        stamps = [p["ts"] for p in sync]
        self.assertEqual(stamps, sorted(stamps, reverse=True))
        self.assertEqual(sync[0]["ts"], tb.stamp(NOW + timedelta(minutes=59)))


class DropAndCCTests(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)

    def test_drop_accepts_only_system_events(self):
        drop = tb.DropInbox(self.dir / "bridge-drop")
        drop.folder.mkdir()
        (drop.folder / "ok.json").write_text(json.dumps({"from": "system", "kind": "event", "text": "A1 mini：印刷完了"}), encoding="utf-8")
        (drop.folder / "user.json").write_text(json.dumps({"from": "user", "kind": "chat", "text": "x"}), encoding="utf-8")
        (drop.folder / "broken.json").write_text("{", encoding="utf-8")
        (drop.folder / "extra.json").write_text(json.dumps({"from": "system", "kind": "event", "text": "x", "id": "y"}), encoding="utf-8")
        posts = drop.take(NOW)
        self.assertEqual([p["text"] for p in posts], ["A1 mini：印刷完了"])
        self.assertTrue(tb.valid_post(posts[0]))
        self.assertEqual(sorted(p.name for p in (drop.folder / "done").iterdir()), ["ok.json"])
        self.assertEqual(sorted(p.name for p in (drop.folder / "rejected").iterdir()), ["broken.json", "extra.json", "user.json"])
        self.assertEqual([p for p in drop.folder.iterdir() if p.is_file()], [])

    def test_hub_routes_and_records_only_keyword_sentences(self):
        hub = tb.Hub(tb.Timeline(self.dir / "data"), tb.DropInbox(self.dir / "drop"), tb.CCInbox(self.dir / "cc"),
            tb.VaultExchange(self.dir / "clone", self.dir / "data"))
        self.assertEqual(hub.utterance("今日はいい天気", NOW), "paste")
        self.assertEqual(hub.drain(), [{"op": "route_notice", "dest": "paste", "text": ""}])
        self.assertEqual(hub.timeline.recent(), [])
        self.assertEqual(hub.utterance("メモ、棚は300mm", NOW), "memo")
        sent = hub.drain()
        self.assertEqual([m["op"] for m in sent], ["timeline_post", "timeline_post", "route_notice"])
        self.assertEqual((sent[0]["post"]["from"], sent[0]["post"]["kind"], sent[0]["post"]["text"]), ("user", "memo", "棚は300mm"))
        self.assertEqual(sent[1]["post"]["text"], "記録しました")
        self.assertEqual(sent[2], {"op": "route_notice", "dest": "memo", "text": "棚は300mm"})
        self.assertEqual(hub.utterance("クロード、テストを直して", NOW), "cc")
        cc = list((self.dir / "cc").iterdir())
        self.assertEqual(len(cc), 1)
        self.assertNotIn(":", cc[0].name)
        self.assertEqual(json.loads(cc[0].read_text(encoding="utf-8"))["route"], "cc")
        self.assertEqual(hub.utterance("リマインド、8時に薬", NOW), "muse")
        self.assertEqual(hub.vault.unsent(), 2)  # the memo and the reminder wait for the Vault
        self.assertEqual(len(hub.timeline.recent()), 4)


class CCBridgeTests(unittest.TestCase):
    """Phase 2C-1: a request goes in by voice, cc answers with cc_bridge.py, the answer
    comes back as a system post."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)
        self.cc = tb.CCInbox(self.dir / "cc-bridge" / "inbox")
        self.hub = tb.Hub(tb.Timeline(self.dir / "data"), tb.DropInbox(self.dir / "drop"), self.cc)

    def run_cc(self, *argv):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            code = cc_bridge.main(list(argv), root=self.dir / "cc-bridge")
        return code, json.loads(out.getvalue()) if out.getvalue() else None

    def test_request_answer_and_post(self):
        self.assertEqual(self.cc.outbox, self.dir / "cc-bridge" / "outbox")
        self.hub.utterance("クロード、棚の寸法を計算して", NOW)
        self.hub.utterance("クロード、テストを直して", NOW + timedelta(seconds=30))
        self.hub.drain()
        code, first = self.run_cc("next")
        self.assertEqual(code, 0)
        self.assertEqual((first["text"], first["source"], first["scope_words"]), ("棚の寸法を計算して", "voice", []))
        code, result = self.run_cc("done", first["id"], "棚の寸法の計算")
        self.assertEqual((code, result["status"], result["text"]), (0, "done", "棚の寸法の計算が終わりました"))
        self.assertEqual(self.run_cc("next")[1]["text"], "テストを直して")  # oldest first, one at a time
        self.assertEqual(self.run_cc("list")[1]["pending"], 1)
        self.hub.take_cc_results(NOW)
        sent = self.hub.drain()
        self.assertEqual([(m["post"]["from"], m["post"]["kind"], m["post"]["text"]) for m in sent],
            [("system", "event", "cc" + chr(0xFF1A) + "棚の寸法の計算が終わりました")])
        self.assertEqual(len(list((self.cc.outbox / "done").iterdir())), 1)
        self.assertEqual([p for p in self.cc.outbox.iterdir() if p.is_file()], [])
        self.assertEqual(len(list((self.cc.folder / "done").iterdir())), 1)
        self.hub.take_cc_results(NOW)
        self.assertEqual(self.hub.drain(), [])  # an answer is posted once
        code, _ = self.run_cc("done", first["id"], "もう一度")
        self.assertEqual(code, 2)  # a handled request cannot be answered again

    def test_request_records_the_turn(self):
        # Phase 3C-2: only an F8 (ptt) turn may confirm a print send.
        self.hub.utterance("クロード、送って", NOW)
        self.hub.utterance("クロード、送って", NOW + timedelta(seconds=30), wake=True)
        items = [json.loads(p.read_text(encoding="utf-8")) for p in sorted(self.cc.folder.glob("*.json"))]
        self.assertEqual([(i["text"], i["source"], i["turn"]) for i in items], [("送って", "voice", "ptt"), ("送って", "voice", "wake")])

    def test_scope_words_refuse_and_broken_results(self):
        self.hub.utterance("クロード、作業フォルダの権限を広げて", NOW)
        code, item = self.run_cc("next")
        self.assertEqual(item["scope_words"], ["権限", "フォルダ"])
        code, result = self.run_cc("refuse", item["id"], "権限やフォルダを広げる依頼は受けられません")
        self.assertEqual(result["text"], "依頼をお断りしました（権限やフォルダを広げる依頼は受けられません）")
        (self.cc.outbox / "broken.json").write_text("{", encoding="utf-8")
        (self.cc.outbox / "extra.json").write_text(json.dumps(dict(result, more=1)), encoding="utf-8")
        (self.cc.outbox / "status.json").write_text(json.dumps(dict(result, status="ok")), encoding="utf-8")
        posts = self.cc.take_results(NOW)
        self.assertEqual(len(posts), 1)
        self.assertTrue(tb.valid_post(posts[0]))
        self.assertEqual(sorted(p.name for p in (self.cc.outbox / "rejected").iterdir()), ["broken.json", "extra.json", "status.json"])
        self.assertIsNone(self.run_cc("next")[1])

    def test_put_skips_known_requests(self):
        post = tb.make_post("muse", "chat", "テストを直して", NOW)
        self.assertTrue(self.cc.put(post, source="vault"))
        self.assertFalse(self.cc.put(post, source="vault"))
        code, item = self.run_cc("next")
        self.assertEqual(item["source"], "vault")
        self.run_cc("fail", item["id"], "テストの修正")
        self.assertFalse(self.cc.put(post, source="vault"))  # handled requests are not taken again
        self.assertEqual(self.cc.take_results(NOW)[0]["text"], "cc" + chr(0xFF1A) + "テストの修正ができませんでした")


class VaultExchangeTests(unittest.TestCase):
    """A local bare repository stands in for the Vault remote."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.remote = self.dir / "remote.git"
        git(self.dir, "init", "--quiet", "--bare", str(self.remote))
        seed = self.dir / "seed"
        git(self.dir, "init", "--quiet", "-b", "techo5-bridge", str(seed))
        self.identity(seed)
        (seed / "techo5-bridge" / "outbox").mkdir(parents=True)
        (seed / "techo5-bridge" / "outbox" / ".keep").write_text("", encoding="utf-8")
        (seed / "techo5-bridge" / "README.md").write_text("exchange\n", encoding="utf-8")
        git(seed, "add", ".")
        git(seed, "commit", "--quiet", "-m", "seed")
        git(seed, "remote", "add", "origin", str(self.remote))
        git(seed, "push", "--quiet", "origin", "techo5-bridge")
        self.muse = self.clone("muse")
        self.bridge_clone = self.clone("bridge")
        self.state = self.dir / "state"
        self.vault = tb.VaultExchange(self.bridge_clone, self.state)

    def identity(self, repo):
        git(repo, "config", "user.name", "test")
        git(repo, "config", "user.email", "test@example.invalid")

    def clone(self, name):
        path = self.dir / name
        git(self.dir, "clone", "--quiet", "--branch", "techo5-bridge", str(self.remote), str(path))
        self.identity(path)
        return path

    def unreachable(self):
        # Windows cannot delete pack files that git just wrote, so point at a missing remote.
        git(self.bridge_clone, "remote", "set-url", "origin", str(self.dir / "missing.git"))

    def remote_files(self):
        out = git(self.dir, "--git-dir", str(self.remote), "ls-tree", "-r", "--name-only", "techo5-bridge").stdout.decode()
        return out.split()

    def test_inbox_and_memo_are_pushed_without_the_text_in_the_message(self):
        post = tb.make_post("user", "chat", "ひみつの本文", NOW)
        memo = tb.make_post("user", "memo", "メモの本文", NOW)
        self.vault.queue_inbox(post, "reminder")
        self.vault.queue_memo(memo)
        self.assertEqual(self.vault.flush(), (2, None))
        self.assertEqual(self.vault.unsent(), 0)
        files = self.remote_files()
        self.assertIn("techo5-bridge/inbox/20261204T210500+0900_" + post["id"] + ".json", files)
        self.assertIn("techo5-bridge/memo/memo-2026-12-04.jsonl", files)
        message = git(self.dir, "--git-dir", str(self.remote), "log", "-1", "--format=%B", "techo5-bridge").stdout.decode("utf-8")
        self.assertNotIn("本文", message)
        self.assertIn("inbox 1 件", message)
        item = json.loads((self.bridge_clone / "techo5-bridge" / "inbox" / ("20261204T210500+0900_" + post["id"] + ".json")).read_text(encoding="utf-8"))
        self.assertEqual((item["route"], item["hint"], item["text"]), ("muse", "reminder", "ひみつの本文"))

    def test_rebase_once_when_muse_pushed_first(self):
        (self.muse / "techo5-bridge" / "outbox" / "outbox-2026-12.jsonl").write_text("", encoding="utf-8")
        git(self.muse, "add", ".")
        git(self.muse, "commit", "--quiet", "-m", "muse")
        git(self.muse, "push", "--quiet", "origin", "techo5-bridge")
        # The bridge commits before it sees Muse's commit: its push is rejected, then rebased once.
        self.vault.queue_memo(tb.make_post("user", "memo", "x", NOW))
        self.vault.git = self.offline_pull(self.vault.git)
        self.assertEqual(self.vault.flush(), (1, None))
        files = self.remote_files()
        self.assertIn("techo5-bridge/outbox/outbox-2026-12.jsonl", files)
        self.assertIn("techo5-bridge/memo/memo-2026-12-04.jsonl", files)

    def offline_pull(self, real):
        def git_call(*args, check=True):
            if args[0] == "pull":
                raise RuntimeError("git pull")
            return real(*args, check=check)
        return git_call

    def test_unpushed_commit_outside_our_folders_stops_without_force(self):
        (self.bridge_clone / "techo5-bridge" / "outbox").mkdir(exist_ok=True)
        (self.bridge_clone / "techo5-bridge" / "outbox" / "oops.jsonl").write_text("x\n", encoding="utf-8")
        git(self.bridge_clone, "add", ".")
        git(self.bridge_clone, "commit", "--quiet", "-m", "not ours")
        (self.muse / "techo5-bridge" / "README.md").write_text("changed\n", encoding="utf-8")
        git(self.muse, "commit", "--quiet", "-am", "muse")
        git(self.muse, "push", "--quiet", "origin", "techo5-bridge")
        self.vault.queue_memo(tb.make_post("user", "memo", "x", NOW))
        self.vault.git = self.offline_pull(self.vault.git)
        self.assertEqual(self.vault.flush(), (0, "outside"))
        self.assertEqual(self.vault.unsent(), 1)  # the memo is kept to send again, never lost

    def test_push_failure_keeps_the_items(self):
        self.vault.queue_inbox(tb.make_post("user", "chat", "x", NOW), "chat")
        self.unreachable()
        sent, problem = self.vault.flush()
        self.assertEqual(sent, 0)
        self.assertIsNotNone(problem)
        self.assertEqual(self.vault.unsent(), 1)

    def test_outbox_by_id_partial_line_and_broken_line(self):
        reply = {"id": tb.new_ulid(NOW.timestamp()), "ts": "2026-12-04T21:06:00+09:00", "from": "muse", "text": "了解です"}
        reminder = {"id": tb.new_ulid(NOW.timestamp() + 1), "ts": "2026-12-04T21:07:00+09:00", "kind": "reminder", "text": "8時です"}
        outbox = self.muse / "techo5-bridge" / "outbox" / "outbox-2026-12.jsonl"
        outbox.write_text(json.dumps(reply, ensure_ascii=False) + "\n{broken\n" + json.dumps(reminder, ensure_ascii=False), encoding="utf-8")
        git(self.muse, "add", ".")
        git(self.muse, "commit", "--quiet", "-m", "muse")
        git(self.muse, "push", "--quiet", "origin", "techo5-bridge")
        found, problem, broken = self.vault.poll_outbox()
        self.assertEqual([p["text"] for p in found], ["了解です"])  # the unfinished last line waits
        self.assertEqual(found[0]["kind"], "chat")
        self.assertEqual(found[0]["ts"], "2026-12-04T21:06:00+09:00")  # Muse's time, not ours
        self.assertEqual((problem, broken), ("broken", 1))
        with outbox.open("a", encoding="utf-8") as f:
            f.write("\n")
        git(self.muse, "commit", "--quiet", "-am", "muse")
        git(self.muse, "push", "--quiet", "origin", "techo5-bridge")
        found, _, _ = self.vault.poll_outbox()
        self.assertEqual([p["text"] for p in found], ["8時です"])  # known ids are not posted again
        self.assertEqual(self.vault.poll_outbox()[0], [])

    def test_hub_round_reports_unsent_once(self):
        hub = tb.Hub(tb.Timeline(self.state), tb.DropInbox(self.dir / "drop"), tb.CCInbox(self.dir / "cc"), self.vault)
        self.unreachable()
        hub.utterance("ミューズ、こんにちは", NOW)
        hub.drain()
        hub.vault_round(NOW)
        hub.vault_round(NOW)
        texts = [m["post"]["text"] for m in hub.drain() if m["op"] == "timeline_post"]
        self.assertEqual(texts, ["Vault へ未送信 1 件"])

    def test_cc_import_from_vault_is_off_unless_allowed(self):
        ask = tb.make_post("muse", "chat", "棚の寸法を計算して", NOW)
        folder = self.muse / "techo5-bridge" / "cc-inbox"
        folder.mkdir()
        (folder / "a.json").write_text(json.dumps(ask, ensure_ascii=False), encoding="utf-8")
        (folder / "b.json").write_text(json.dumps(dict(ask, text="x", extra=1)), encoding="utf-8")
        git(self.muse, "add", ".")
        git(self.muse, "commit", "--quiet", "-m", "muse")
        git(self.muse, "push", "--quiet", "origin", "techo5-bridge")
        cc = tb.CCInbox(self.dir / "cc" / "inbox")
        hub = tb.Hub(tb.Timeline(self.state), tb.DropInbox(self.dir / "drop"), cc, self.vault)
        hub.vault_round(NOW)
        self.assertFalse(cc.folder.exists())  # the default: nothing is copied
        self.assertEqual(hub.drain(), [])
        hub.cc_import = True
        hub.vault_round(NOW)
        hub.vault_round(NOW)
        items = [json.loads(p.read_text(encoding="utf-8")) for p in cc.folder.iterdir()]
        self.assertEqual([(i["id"], i["source"], i["route"]) for i in items], [(ask["id"], "vault", "cc")])
        self.assertEqual([m["post"]["text"] for m in hub.drain()], ["cc への依頼が Vault から 1 件届きました"])
        self.assertEqual(git(self.bridge_clone, "status", "--porcelain").stdout, b"")  # the clone is only read


if __name__ == "__main__":
    unittest.main()


class A1WatchTests(unittest.TestCase):
    """Phase 3C: start, finish and failure go out once each, through bridge-drop."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)
        self.source = self.dir / "monitor_local" / "status.json"
        self.source.parent.mkdir()
        self.watch = tb.A1Watch(self.source, self.dir / "data" / "a1-state.json")

    def status(self, state, job=None, error=0, at=NOW):
        self.source.write_text(json.dumps({"version": 1, "updated_at": tb.stamp(at), "printer": {
            "state": state, "job_name": job, "progress_pct": 0, "print_error": error, "hms": []}}), encoding="utf-8")

    def step(self, state, job=None, error=0, at=NOW, watch=None):
        self.status(state, job, error, at)
        return [kind for kind, _ in (watch or self.watch).poll(at)]

    def test_one_print_and_its_repeats(self):
        self.assertEqual(self.step("IDLE"), [])  # first run ever: remember only
        self.assertEqual(self.step("PREPARE", "棚板"), ["start"])
        self.assertEqual(self.step("RUNNING", "棚板"), [])
        self.assertEqual(self.step("PAUSE", "棚板"), [])
        self.assertEqual(self.step("RUNNING", "棚板"), [])  # resume is not a new print
        self.assertEqual(self.step("RUNNING", "棚板"), [])
        self.assertEqual(self.step("OFFLINE", "棚板"), [])
        self.status("FINISH", "棚板")
        self.assertEqual(self.watch.poll(NOW), [("finish", "印刷が終わりました: 棚板")])
        self.assertEqual(self.step("FINISH", "棚板"), [])
        # A restarted bridge (a new watch, the same state file) posts nothing again.
        self.assertEqual(self.step("FINISH", "棚板", watch=tb.A1Watch(self.source, self.watch.state)), [])
        self.assertEqual(self.step("IDLE"), [])

    def test_failures_stale_and_restart_catch_up(self):
        self.step("IDLE")
        self.assertEqual(self.step("RUNNING", "ふた"), ["start"])
        self.assertEqual(self.step("RUNNING", "ふた", error=0x07FF8010), ["fail"])
        self.assertEqual(self.step("FAILED", "ふた"), [])  # the same failure once
        self.assertEqual(self.step("RUNNING", "箱"), ["start"])
        # The bridge was down while the print finished: the next start catches it up once.
        later = tb.A1Watch(self.source, self.watch.state)
        self.assertEqual(self.step("FINISH", "箱", watch=later), ["finish"])
        # A copy older than two minutes means the monitor stopped: nothing.
        self.status("RUNNING", "次", at=NOW - timedelta(minutes=5))
        self.assertEqual(self.watch.poll(NOW), [])
        self.source.write_text("{", encoding="utf-8")
        self.assertEqual(self.watch.poll(NOW), [])

    def test_hub_posts_through_bridge_drop(self):
        hub = tb.Hub(tb.Timeline(self.dir / "data"), tb.DropInbox(self.dir / "drop"), tb.CCInbox(self.dir / "cc"), a1=self.watch)
        self.status("IDLE")
        hub.watch_a1(NOW)
        self.status("RUNNING", "ミニ棚")
        hub.watch_a1(NOW)
        self.assertEqual(len(list((self.dir / "drop").glob("*.json"))), 1)
        hub.take_drops(NOW)
        posts = [m["post"] for m in hub.drain() if m["op"] == "timeline_post"]
        self.assertEqual([(p["from"], p["kind"], p["text"]) for p in posts], [("system", "event", "印刷を始めました: ミニ棚")])

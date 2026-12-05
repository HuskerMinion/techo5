import asyncio
import json
import unittest
import tempfile
from pathlib import Path

from voice_bridge import MAX_PCM, Session, bridge_loop, connection, read_config, startup_step, StartupError


class BridgeLoopTests(unittest.IsolatedAsyncioTestCase):
    async def test_loop_reads_drops_and_cc_results_every_round(self):
        calls = []

        class Hub:
            def watch_a1(self):
                calls.append("a1")

            def take_drops(self):
                calls.append("drop")

            def take_cc_results(self):
                calls.append("cc")
                raise OSError("a failure in one step does not stop the loop")

            def vault_round(self):
                calls.append("vault")

        task = asyncio.create_task(bridge_loop(Hub(), drop_every=0.01, vault_every=60))
        # Wait for two rounds, not a fixed time: slow CI runners take longer per round.
        for _ in range(500):
            if len(calls) >= 7:
                break
            await asyncio.sleep(0.01)
        task.cancel()
        with self.assertRaises(asyncio.CancelledError):
            await task
        self.assertEqual(calls[:7], ["a1", "drop", "cc", "vault", "a1", "drop", "cc"])


class ExitKeyTests(unittest.IsolatedAsyncioTestCase):
    async def run_with_esc(self, **kwargs):
        import ssl
        import sys
        from types import SimpleNamespace
        from unittest.mock import patch
        import voice_bridge
        import timeline_bridge
        callbacks = []
        context = ssl.create_default_context
        # The phase 2B bridge loop runs inside run(): keep its files in a temporary folder.
        scratch = Path(tempfile.mkdtemp())
        cfg = {"url": "wss://127.0.0.1:9/ptt", "token": "x" * 64, "ca_file": "unused", "stt_prompt": None,
            "vault_clone": str(scratch / "clone")}
        # Stand-ins for the Windows-only keyboard and clipboard packages, so the
        # Linux CI (websockets only) runs the same check without a real key hook.
        keyboard = SimpleNamespace(KEY_DOWN="down", hook=lambda hook: callbacks.append(hook) or hook,
            unhook=lambda handle: None, press_and_release=lambda keys: None)
        pyperclip = SimpleNamespace(copy=lambda text: None)
        with patch.dict(sys.modules, {"keyboard": keyboard, "pyperclip": pyperclip}), \
                patch.object(timeline_bridge, "ROOT", scratch), \
                patch.object(voice_bridge.ssl, "create_default_context", lambda cafile=None: context()):
            task = asyncio.create_task(voice_bridge.run(cfg, None, **kwargs))
            # Bounded: if run() fails before registering the hook, report it instead of waiting forever.
            for _ in range(500):
                if callbacks or task.done():
                    break
                await asyncio.sleep(0.01)
            if not callbacks:
                task.cancel()
                await asyncio.gather(task, return_exceptions=True)
                self.fail("run() did not register the key hook")
            callbacks[0](SimpleNamespace(name="esc", event_type=keyboard.KEY_DOWN))
            done, _ = await asyncio.wait({task}, timeout=3)
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
            return bool(done)

    async def test_esc_in_another_app_does_not_stop_client(self):
        import importlib.util
        # run() imports websockets; the Windows CI job installs no Python packages.
        if importlib.util.find_spec("websockets") is None:
            self.skipTest("websockets is not installed")
        self.assertFalse(await self.run_with_esc())
        self.assertTrue(await self.run_with_esc(exit_key="esc"))


class StartupTests(unittest.TestCase):
    def test_missing_configuration_and_certificate(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "pc.json"
            with self.assertRaises(StartupError) as error:
                startup_step("CONFIG", lambda: read_config(path))
            self.assertEqual(str(error.exception), "CONFIG")
            path.write_text(json.dumps({"url": "wss://127.0.0.1:17327/ptt",
                "token": "x" * 64, "ca_file": str(Path(folder) / "absent.pem")}))
            with self.assertRaises(ValueError):
                read_config(path)

    def test_safe_error_category_and_invalid_config(self):
        def private_error():
            raise ValueError("Bearer must-never-appear")
        with self.assertRaises(StartupError) as error:
            startup_step("TLS", private_error)
        self.assertEqual(str(error.exception), "TLS")
        with tempfile.TemporaryDirectory() as folder:
            cert = Path(folder) / "cert.pem"
            cert.touch()
            cfg = {"url": "wss://127.0.0.1:bad/ptt", "token": "x" * 64, "ca_file": str(cert)}
            path = Path(folder) / "pc.json"
            path.write_text(json.dumps(cfg))
            with self.assertRaises(ValueError):
                read_config(path)
            cfg.update(url="wss://127.0.0.1:17327/ptt", token="x" * 32 + "\n")
            path.write_text(json.dumps(cfg))
            with self.assertRaises(ValueError):
                read_config(path)

    def test_stt_model_and_vocabulary(self):
        with tempfile.TemporaryDirectory() as folder:
            cert = Path(folder) / "cert.pem"
            cert.touch()
            path = Path(folder) / "pc.json"
            base = {"url": "wss://127.0.0.1:17327/ptt", "token": "x" * 64, "ca_file": str(cert)}
            path.write_text(json.dumps(base))
            cfg = read_config(path)
            self.assertEqual(cfg["stt_model"], "small")
            # Phase 2B: the routing keywords are always in the vocabulary.
            self.assertEqual(cfg["stt_prompt"], "ミューズ、クロード、メモ、リマインド、予定。")
            self.assertEqual(cfg["vault_clone"], r"C:\EchoShow\vault-bridge")
            self.assertIs(cfg["cc_vault_import"], False)  # phase 2C: off until the owner allows it
            path.write_text(json.dumps({**base, "stt_model": "large-v3-turbo",
                "stt_vocabulary": ["Claude", " Vault ", "や印工務店", "メモ"]}), encoding="utf-8")
            cfg = read_config(path)
            self.assertEqual(cfg["stt_model"], "large-v3-turbo")
            self.assertEqual(cfg["stt_prompt"], "Claude、Vault、や印工務店、メモ、ミューズ、クロード、リマインド、予定。")
            path.write_text(json.dumps({**base, "stt_vocabulary": [f"w{i}" for i in range(36)]}))
            with self.assertRaises(ValueError):
                read_config(path)  # 36 words and 5 keywords exceed 40: stop, do not drop words
            for bad in ({"stt_model": "large-v3"}, {"stt_vocabulary": "Claude"},
                    {"stt_vocabulary": [""]}, {"stt_vocabulary": ["x" * 33]},
                    {"stt_vocabulary": ["x"] * 41}, {"vault_clone": ""}, {"cc_vault_import": "yes"}, {"a1_status": ""}):
                path.write_text(json.dumps({**base, **bad}))
                with self.assertRaises(ValueError):
                    read_config(path)


class SessionTests(unittest.TestCase):
    def test_fast_key_up_and_repeat(self):
        s = Session()
        start = s.key("down")
        self.assertIsNone(s.key("down"))
        stop = s.key("up")
        self.assertEqual(start["id"], stop["id"])
        s.receive(json.dumps({"op": "started", "id": s.id}))
        s.receive(bytes(640))
        pcm = s.receive(json.dumps({"op": "stopped", "id": s.id}))
        self.assertEqual(len(pcm), 640)
        self.assertEqual(s.phase, "TRANSCRIBING")
        self.assertEqual(len(s.pcm), 0)
        with self.assertRaises(ValueError):
            s.receive(json.dumps({"op": "stopped", "id": s.id}))

    def test_bounds_and_reconnect_while_held(self):
        s = Session()
        s.key("down")
        s.pcm.extend(bytes(MAX_PCM))
        with self.assertRaises(ValueError):
            s.receive(bytes(640))
        s.clear()
        self.assertEqual(len(s.pcm), 0)
        self.assertIsNone(s.key("down"))
        s.key("up")
        self.assertIsNotNone(s.key("down"))


class FakeSocket:
    def __init__(self, events):
        self.incoming = asyncio.Queue()
        self.sent = []
        self.events = events

    async def recv(self):
        value = await self.incoming.get()
        if isinstance(value, Exception):
            raise value
        return value

    async def send(self, raw):
        msg = json.loads(raw)
        self.sent.append(msg)
        op, sid = msg["op"], msg.get("id", "")
        if op == "start":
            await self.incoming.put(json.dumps({"op": "started", "id": sid}))
            await self.incoming.put(bytes(640))
            await self.incoming.put(bytes(640))
            # Actual production loop sees key release while transport is asynchronous.
            await asyncio.sleep(0.01)
            await self.events.put("up")
        elif op == "stop":
            await self.incoming.put(json.dumps({"op": "stopped", "id": sid}))
        elif op == "done":
            await self.incoming.put(json.dumps({"op": "idle", "id": sid}))


class ConnectionTests(unittest.IsolatedAsyncioTestCase):
    async def test_no_speech_result_finishes_without_clipboard_or_paste(self):
        events = asyncio.Queue()
        ws = FakeSocket(events)
        s = Session()
        pasted, recordings = [], []
        original_send = ws.send
        async def send(raw):
            await original_send(raw)
            if json.loads(raw)["op"] == "done":
                events.put_nowait("exit")
        ws.send = send
        def transcribe(pcm):
            recordings.append(pcm)
            return ""
        events.put_nowait("down")
        self.assertFalse(await asyncio.wait_for(connection(ws, events, s, transcribe, pasted.append), 2))
        self.assertEqual(len(recordings), 1)
        self.assertEqual(pasted, [])
        self.assertEqual(sum(m["op"] == "done" for m in ws.sent), 1)
        self.assertEqual(s.phase, "IDLE")
        self.assertEqual(len(s.pcm), 0)

    async def test_fixture_transcription_single_paste_and_heartbeat(self):
        events = asyncio.Queue()
        ws = FakeSocket(events)
        s = Session()
        pasted, recordings = [], []
        def transcribe(pcm):
            recordings.append(pcm)
            return "日本語の音声入力テスト"
        def paste(text):
            pasted.append(text)
            events.put_nowait("exit")
        events.put_nowait("down")
        self.assertFalse(await asyncio.wait_for(connection(ws, events, s, transcribe, paste), 2))
        self.assertEqual(pasted, ["日本語の音声入力テスト"])
        self.assertEqual(len(recordings), 1)
        self.assertEqual(len(recordings[0]), 1280)
        self.assertEqual(len(s.pcm), 0)
        self.assertTrue(any(m["op"] == "ping" for m in ws.sent))
        self.assertEqual(sum(m["op"] == "stop" for m in ws.sent), 1)

    async def _run_with_hub(self, spoken):
        import timeline_bridge as tb
        folder = Path(tempfile.mkdtemp())
        hub = tb.Hub(tb.Timeline(folder / "data"), tb.DropInbox(folder / "drop"), tb.CCInbox(folder / "cc"),
            tb.VaultExchange(folder / "clone", folder / "data"))
        hub.post(tb.make_post("muse", "chat", "前からある投稿"))
        events = asyncio.Queue()
        ws = FakeSocket(events)
        pasted = []
        original_send = ws.send
        async def send(raw):
            await original_send(raw)
            if json.loads(raw)["op"] == "route_notice":
                events.put_nowait("exit")
        ws.send = send
        events.put_nowait("down")
        await asyncio.wait_for(connection(ws, events, Session(), lambda pcm: spoken, pasted.append, hub=hub), 3)
        return ws.sent, pasted, hub

    async def test_phase2b_sync_first_and_keyword_sentence_is_routed_not_pasted(self):
        sent, pasted, hub = await self._run_with_hub("ミューズ、明日の天気は？")
        self.assertEqual(sent[0]["op"], "timeline_sync")
        self.assertEqual([p["text"] for p in sent[0]["posts"]], ["前からある投稿"])
        self.assertEqual(pasted, [])
        posts = [m["post"] for m in sent if m["op"] == "timeline_post"]
        self.assertEqual([(p["from"], p["text"]) for p in posts], [("user", "明日の天気は？")])
        self.assertEqual([m for m in sent if m["op"] == "route_notice"], [{"op": "route_notice", "dest": "muse", "text": "明日の天気は？"}])
        self.assertEqual(hub.vault.unsent(), 1)

    async def test_phase2b_plain_sentence_is_pasted_and_not_recorded(self):
        sent, pasted, hub = await self._run_with_hub("メモリを増やしたい")
        self.assertEqual(pasted, ["メモリを増やしたい"])
        self.assertFalse(any(m["op"] == "timeline_post" for m in sent))
        self.assertEqual([m for m in sent if m["op"] == "route_notice"], [{"op": "route_notice", "dest": "paste", "text": ""}])
        self.assertEqual([p["text"] for p in hub.timeline.recent()], ["前からある投稿"])

    async def test_disconnect_during_stt_does_not_paste(self):
        events = asyncio.Queue()
        ws = FakeSocket(events)
        s = Session()
        pasted = []
        def transcribe(_):
            import time
            time.sleep(0.1)
            return "discard"
        original_send = ws.send
        async def send(raw):
            await original_send(raw)
            if json.loads(raw)["op"] == "stop":
                await ws.incoming.put(ConnectionError("disconnected"))
        ws.send = send
        events.put_nowait("down")
        with self.assertRaises(ConnectionError):
            await asyncio.wait_for(connection(ws, events, s, transcribe, pasted.append), 2)
        self.assertEqual(pasted, [])
        self.assertEqual(s.phase, "IDLE")


if __name__ == "__main__":
    unittest.main()


class WakeSocket(FakeSocket):
    """The device side of a wake word turn: after start it sends `chunks` PCM messages
    of the given loudness, and answers stop and done like the device does."""

    def __init__(self, events, chunks, loud=0):
        super().__init__(events)
        self.chunks, self.loud = chunks, loud

    async def send(self, raw):
        msg = json.loads(raw)
        self.sent.append(msg)
        op, sid = msg["op"], msg.get("id", "")
        if op == "start":
            await self.incoming.put(json.dumps({"op": "started", "id": sid}))
            import array
            pcm = array.array("h", [self.loud, -self.loud] * 160).tobytes()
            for _ in range(self.chunks):
                await self.incoming.put(pcm)
        elif op == "stop":
            await self.incoming.put(json.dumps({"op": "stopped", "id": sid}))
        elif op == "done":
            await self.incoming.put(json.dumps({"op": "idle", "id": sid}))


class WakeTests(unittest.IsolatedAsyncioTestCase):
    """Phase 3B: a turn the wake word opened ends on silence and is never pasted."""

    def hub(self):
        import timeline_bridge as tb
        folder = Path(tempfile.mkdtemp())
        return tb.Hub(tb.Timeline(folder / "data"), tb.DropInbox(folder / "drop"), tb.CCInbox(folder / "cc"),
            tb.VaultExchange(folder / "clone", folder / "data")), folder / "data"

    def wakelog(self, folder):
        files = list(folder.glob("wakeword-*.jsonl"))
        return [json.loads(line) for f in files for line in f.read_text(encoding="utf-8").splitlines()]

    async def run_wake(self, spoken, chunks=80, loud=0, hub=None, stop_on="done"):
        events = asyncio.Queue()
        ws = WakeSocket(events, chunks, loud)
        original = ws.send
        async def send(raw):
            await original(raw)
            if json.loads(raw)["op"] == stop_on:
                events.put_nowait("exit")
        ws.send = send
        await ws.incoming.put(json.dumps({"op": "wake", "id": "", "score": 0.93}))
        pasted, heard = [], []
        def transcribe(pcm):
            heard.append(len(pcm))
            return spoken
        if hub is None:
            asyncio.get_running_loop().call_later(0.3, events.put_nowait, "exit")
        await asyncio.wait_for(connection(ws, events, Session(), transcribe, pasted.append, hub=hub), 5)
        return ws, pasted, heard

    async def test_plain_sentence_goes_to_muse_and_is_never_pasted(self):
        hub, data = self.hub()
        ws, pasted, heard = await self.run_wake("今日の予定を教えて", hub=hub, stop_on="route_notice")
        self.assertEqual(pasted, [])
        self.assertEqual([m for m in ws.sent if m["op"] == "route_notice"],
            [{"op": "route_notice", "dest": "muse", "text": "今日の予定を教えて"}])
        self.assertEqual(hub.vault.unsent(), 1)
        log = self.wakelog(data)
        self.assertEqual([(l["score"], l["outcome"], l["dest"]) for l in log], [(0.93, "routed", "muse")])
        self.assertEqual(set(log[0]), {"ts", "score", "outcome", "dest"})  # no words, no audio

    async def test_keyword_still_routes_and_empty_is_counted(self):
        hub, data = self.hub()
        await self.run_wake("メモ、牛乳を買う", hub=hub, stop_on="route_notice")
        await self.run_wake("リマインド、8時に薬", hub=hub, stop_on="route_notice")
        await self.run_wake("", hub=hub)
        self.assertEqual([(l["outcome"], l["dest"]) for l in self.wakelog(data)],
            [("routed", "memo"), ("routed", "remind"), ("empty", "none")])

    async def test_ends_after_silence_or_fifteen_seconds(self):
        hub, _ = self.hub()
        ws, _, heard = await self.run_wake("", chunks=80, hub=hub)
        self.assertEqual(sum(m["op"] == "stop" for m in ws.sent), 1)
        self.assertEqual(heard, [80 * 640])  # 1.5 s of silence after 75 chunks; the rest was in flight
        ws, _, heard = await self.run_wake("", chunks=760, loud=3000, hub=hub)
        self.assertEqual(sum(m["op"] == "stop" for m in ws.sent), 1)
        self.assertEqual(heard, [760 * 640])  # loud all along: stopped at 15 s (750 chunks)

    async def test_no_bridge_no_turn(self):
        ws, pasted, heard = await self.run_wake("貼ってはいけない", hub=None)
        self.assertFalse(any(m["op"] == "start" for m in ws.sent))
        self.assertEqual((pasted, heard), ([], []))

    async def test_training_recorder_keeps_the_clip_and_no_text(self):
        import wake_record
        folder = Path(tempfile.mkdtemp())
        rec = wake_record.Recorder(folder)
        rec.start("muse", 5)
        events = asyncio.Queue()
        ws = FakeSocket(events)
        original = ws.send
        async def send(raw):
            await original(raw)
            if json.loads(raw)["op"] == "done":
                events.put_nowait("exit")
        ws.send = send
        heard, pasted = [], []
        events.put_nowait("down")
        await asyncio.wait_for(connection(ws, events, Session(), lambda pcm: heard.append(pcm) or "x",
            pasted.append, recorder=rec), 3)
        self.assertEqual((heard, pasted), ([], []))
        self.assertEqual(rec.count("muse"), 1)
        rec.stop()
        self.assertFalse(rec.active())

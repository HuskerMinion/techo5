"""TECHO5 phase 2B PC bridge: the timeline and where a spoken sentence goes.

- The timeline's record is append-only JSONL under %LOCALAPPDATA%/YZRS-TECHO5/bridge-data
  (one file a month), with a readable .md for each day rebuilt on every append.
- A sentence that starts with a keyword (ミューズ、クロード、メモ、リマインド、予定) is
  recorded and routed; any other sentence is pasted as before and never recorded.
- System posts can be dropped as files into bridge-drop.
- 「クロード、〜」 becomes a request file in cc-bridge/inbox; cc answers in cc-bridge/outbox
  (cc_bridge.py), and each answer becomes a system post (phase 2C-1).
- Muse is outside the LAN, so posts for Muse and memos go through a dedicated clone of
  the Vault on the exchange branch, and Muse's replies come back through its outbox.

Nothing here logs what was said. Standard library only, so it is testable anywhere.
"""
import json
import os
import re
import secrets
import shutil
import subprocess
import threading
import time
import unicodedata
from collections import deque
from datetime import datetime, timedelta, timezone
from pathlib import Path

JST = timezone(timedelta(hours=9))
MAX_TEXT = 2000
MAX_POSTS = 50
MAX_SYNC = 128 * 1024
MAX_DROP = 16 * 1024
ROOT = Path(os.environ.get("LOCALAPPDATA", "")) / "YZRS-TECHO5"
DEFAULT_CLONE = r"C:\EchoShow\vault-bridge"  # dedicated clone of the exchange branch
KINDS = {"user": ("chat", "memo"), "muse": ("chat", "event", "reminder"), "system": ("event",)}
CROCKFORD = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
ULID = re.compile(r"[0-9A-HJKMNP-TV-Z]{26}")
STAMP = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}")
HIRAGANA_FIRST, HIRAGANA_LAST = 0x3041, 0x3096
IDEOGRAPHIC_SPACE = chr(0x3000)


def log(message):
    """Fixed, content-free status lines for the PTT log."""
    print("BRIDGE " + message, flush=True)


def new_ulid(now=None):
    """Millisecond time and 80 random bits, in Crockford base32 (sorts by time)."""
    ms = int((now if now is not None else time.time()) * 1000)
    value = (ms << 80) | secrets.randbits(80)
    return "".join(CROCKFORD[(value >> (5 * i)) & 31] for i in range(25, -1, -1))


def stamp(dt):
    return dt.astimezone(JST).isoformat(timespec="seconds")


def parse_stamp(value):
    if not isinstance(value, str) or not STAMP.fullmatch(value):
        return None
    try:
        return datetime.fromisoformat(value)
    except ValueError:
        return None


def clip(text):
    """At most MAX_TEXT characters; a cut text ends with an ellipsis."""
    return text if len(text) <= MAX_TEXT else text[:MAX_TEXT - 1] + "…"


def make_post(from_, kind, text, now=None, id_=None, ts=None):
    now = now or datetime.now(JST)
    return {"id": id_ or new_ulid(now.timestamp()), "ts": ts or stamp(now), "from": from_, "kind": kind, "text": clip(text)}


def valid_post(post):
    """The fixed shared schema; extra fields are not allowed."""
    return (isinstance(post, dict) and set(post) == {"id", "ts", "from", "kind", "text"}
        and isinstance(post["id"], str) and ULID.fullmatch(post["id"]) is not None
        and parse_stamp(post["ts"]) is not None
        and post["kind"] in KINDS.get(post["from"], ())
        and isinstance(post["text"], str) and 0 < len(post["text"]) <= MAX_TEXT)


def dumps(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def write_atomic(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name("." + path.name + ".tmp")
    with open(tmp, "wb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)


class Timeline:
    """The PC's record of the timeline: timeline-YYYY-MM.jsonl, newest appended last."""

    def __init__(self, folder=None):
        self.folder = Path(folder) if folder else ROOT / "bridge-data"
        self.lock = threading.Lock()  # the voice loop and the Vault worker both append

    def month_file(self, ts):
        return self.folder / ("timeline-" + ts[:7] + ".jsonl")

    def append(self, post):
        if not valid_post(post):
            raise ValueError("invalid post")
        with self.lock:
            path = self.month_file(post["ts"])
            path.parent.mkdir(parents=True, exist_ok=True)
            with open(path, "ab") as f:
                f.write((dumps(post) + "\n").encode("utf-8"))
                f.flush()
                os.fsync(f.fileno())
            self.render_day(post["ts"][:10])

    def posts(self, month_files=2):
        """Valid posts from the newest month files, deduplicated by id."""
        files = sorted(self.folder.glob("timeline-????-??.jsonl"))[-month_files:]
        seen, out = set(), []
        for path in files:
            for line in path.read_bytes().split(b"\n"):
                try:
                    post = json.loads(line)
                except ValueError:
                    continue
                if valid_post(post) and post["id"] not in seen:
                    seen.add(post["id"])
                    out.append(post)
        return out

    def recent(self):
        """Newest first, at most MAX_POSTS posts and MAX_SYNC bytes of JSON."""
        posts = sorted(self.posts(), key=lambda p: (parse_stamp(p["ts"]), p["id"]), reverse=True)
        out, size = [], 2
        for post in posts[:MAX_POSTS]:
            size += len(dumps(post).encode("utf-8")) + 1
            if size > MAX_SYNC:
                break
            out.append(post)
        return out

    def render_day(self, day):
        """Rebuild the readable timeline-YYYY-MM-DD.md for one day (JST)."""
        names = {"user": "や印", "muse": "Muse", "system": "SYSTEM"}
        rows = [p for p in self.posts() if parse_stamp(p["ts"]).astimezone(JST).strftime("%Y-%m-%d") == day]
        rows.sort(key=lambda p: (parse_stamp(p["ts"]), p["id"]))
        lines = ["# タイムライン " + day, ""]
        for p in rows:
            at = parse_stamp(p["ts"]).astimezone(JST).strftime("%H:%M")
            kind = "" if p["kind"] in ("chat", "event") else "（" + {"memo": "メモ", "reminder": "リマインド"}[p["kind"]] + "）"
            body = p["text"].replace("\r", "").replace("\n", "\n  ")
            lines.append("- " + at + " " + names[p["from"]] + kind + ": " + body)
        write_atomic(self.folder / ("timeline-" + day + ".md"), ("\n".join(lines) + "\n").encode("utf-8"))


# Keyword table, kept in one place. Keys are compared after normalize(); the value is
# (destination, Muse hint). Owner adopted the keywords on 2026-12-02.
KEYWORDS = {
    "ミューズ": ("muse", "chat"),
    "MUSE": ("muse", "chat"),
    "クロード": ("cc", None),
    "CLAUDE": ("cc", None),
    "メモ": ("memo", None),
    "MEMO": ("memo", None),
    "リマインド": ("muse", "reminder"),
    "予定": ("muse", "schedule"),
    "ヨテイ": ("muse", "schedule"),
}
# Words added to the Whisper vocabulary so these come out in the spelling above.
VOCABULARY = ("ミューズ", "クロード", "メモ", "リマインド", "予定")
DELIMITERS = "、。,.，． !?！？" + IDEOGRAPHIC_SPACE


def normalize(text):
    """Width (NFKC), case, and hiragana to katakana; spaces at the ends removed."""
    text = unicodedata.normalize("NFKC", text).strip().upper()
    return "".join(chr(ord(c) + 0x60) if HIRAGANA_FIRST <= ord(c) <= HIRAGANA_LAST else c for c in text)


def route(text):
    """(destination, hint, body). A keyword counts only when a comma, a full stop or a
    space follows it, so メモリ or 予定通り stay ordinary sentences to paste."""
    text = text.strip()
    for end in range(1, min(len(text), 12)):
        head, rest = normalize(text[:end]), text[end:]
        if head in KEYWORDS and rest and rest[0] in DELIMITERS:
            body = rest.lstrip(DELIMITERS)
            if body:
                dest, hint = KEYWORDS[head]
                return dest, hint, body
    return "paste", None, text


def file_stamp(ts):
    """20261203T210500+0900: an ISO time without characters Windows forbids."""
    return ts.replace("-", "").replace(":", "")


class DropInbox:
    """bridge-drop: {"from":"system","kind":"event","text":...} files become system posts."""

    def __init__(self, folder=None):
        self.folder = Path(folder) if folder else ROOT / "bridge-drop"

    def put(self, text, now=None):
        """Leaves a system event for the next take (phase 3C: the A1 watch uses it)."""
        now = now or datetime.now(JST)
        name = file_stamp(stamp(now)) + "_" + new_ulid(now.timestamp()) + ".json"
        write_atomic(self.folder / name, dumps({"from": "system", "kind": "event", "text": clip(text)}).encode("utf-8"))

    def take(self, now=None):
        def parse(value):
            if (isinstance(value, dict) and set(value) == {"from", "kind", "text"} and value["from"] == "system"
                    and value["kind"] == "event" and isinstance(value["text"], str) and value["text"].strip()):
                return make_post("system", "event", value["text"].strip(), now)
            return None
        return take_files(self.folder, parse, "drop")


def take_files(folder, parse, label):
    """Each file in folder, oldest name first, is parsed once and moved to done/ or
    rejected/. A file that cannot be moved yet (still being written) waits a round."""
    posts = []
    if not folder.is_dir():
        return posts
    for path in sorted(p for p in folder.iterdir() if p.is_file() and not p.name.startswith(".")):
        post = None
        try:
            if path.stat().st_size <= MAX_DROP:
                post = parse(json.loads(path.read_bytes().decode("utf-8-sig")))
        except (OSError, ValueError):
            post = None
        target = folder / ("done" if post else "rejected")
        target.mkdir(exist_ok=True)
        try:
            shutil.move(str(path), str(target / path.name))
        except OSError:
            continue
        if post:
            posts.append(post)
        else:
            log(label + " rejected")
    return posts


class CCInbox:
    """cc-bridge (phase 2C-1). 「クロード、〜」 lands in inbox/ as a request. cc, started
    by hand, handles the oldest one and answers in outbox/ (cc_bridge.py writes both
    sides); the bridge turns each answer into a system post 「cc：…」."""

    STATUS = ("done", "refused", "failed")
    RESULT_KEYS = {"id", "ts", "status", "text"}

    def __init__(self, folder=None, outbox=None):
        self.folder = Path(folder) if folder else ROOT / "cc-bridge" / "inbox"
        self.outbox = Path(outbox) if outbox else self.folder.parent / "outbox"

    def name(self, post):
        return file_stamp(post["ts"]) + "_" + post["id"] + ".json"

    def put(self, post, source="voice", turn=None):
        """False when this request is already here, pending or handled. turn (phase 3C-2):
        "ptt" or "wake" for a spoken request; only a ptt turn may confirm a print send."""
        name = self.name(post)
        if (self.folder / name).exists() or (self.folder / "done" / name).exists():
            return False
        item = dict(post, route="cc", source=source)
        if turn:
            item["turn"] = turn
        write_atomic(self.folder / name, dumps(item).encode("utf-8"))
        return True

    def take_results(self, now=None):
        def parse(value):
            if (isinstance(value, dict) and set(value) == self.RESULT_KEYS and value["status"] in self.STATUS
                    and isinstance(value["id"], str) and ULID.fullmatch(value["id"])
                    and isinstance(value["text"], str) and value["text"].strip()):
                return make_post("system", "event", "cc" + chr(0xFF1A) + value["text"].strip(), now)
            return None
        return take_files(self.outbox, parse, "cc result")


class VaultExchange:
    """The exchange branch in a dedicated Vault clone. The bridge writes inbox/ and memo/
    only, pulls with --ff-only, commits and pushes at once, and allows one pull --rebase
    when its own unpushed commits touch only those folders. No force push, no merge."""

    BRANCH = "techo5-bridge"
    BASE = "techo5-bridge"  # folder inside the branch
    MINE = ("inbox/", "memo/")

    def __init__(self, clone, state=None, git="git", timeout=60):
        self.clone = Path(clone)
        self.state = Path(state) if state else ROOT / "bridge-data"
        self.git_exe = git
        self.timeout = timeout
        self.pending = self.state / "vault-pending"

    def git(self, *args, check=True):
        options = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}
        env = dict(os.environ, GIT_TERMINAL_PROMPT="0")
        done = subprocess.run([self.git_exe, *args], cwd=self.clone, capture_output=True, timeout=self.timeout, env=env, **options)
        if check and done.returncode != 0:
            raise RuntimeError("git " + args[0])
        return done

    # Writing: every item waits in vault-pending until it has been pushed.
    def queue_inbox(self, post, hint):
        item = {"type": "inbox", "name": file_stamp(post["ts"]) + "_" + post["id"] + ".json",
            "content": dict(post, route="muse", hint=hint)}
        write_atomic(self.pending / (post["id"] + ".json"), dumps(item).encode("utf-8"))

    def queue_memo(self, post):
        item = {"type": "memo", "name": "memo-" + parse_stamp(post["ts"]).astimezone(JST).strftime("%Y-%m-%d") + ".jsonl",
            "content": post}
        write_atomic(self.pending / (post["id"] + ".json"), dumps(item).encode("utf-8"))

    def unsent(self):
        return len(list(self.pending.glob("*.json"))) if self.pending.is_dir() else 0

    def flush(self):
        """Send what is pending. Returns (sent, problem); problem is a fixed word or None."""
        items = sorted(self.pending.glob("*.json")) if self.pending.is_dir() else []
        if not items:
            return 0, None
        try:
            self.git("pull", "--ff-only", "--quiet", "origin", self.BRANCH)
        except Exception:
            pass  # offline or behind our own unpushed commit: the push below decides
        base = self.clone / self.BASE
        counts = {"inbox": 0, "memo": 0}
        for path in items:
            item = json.loads(path.read_text(encoding="utf-8"))
            content = item["content"]
            if item["type"] == "inbox":
                target = base / "inbox" / item["name"]
                if not target.exists():
                    write_atomic(target, (dumps(content) + "\n").encode("utf-8"))
            else:
                target = base / "memo" / item["name"]
                target.parent.mkdir(parents=True, exist_ok=True)
                old = target.read_bytes() if target.exists() else b""
                if content["id"].encode() not in old:
                    with open(target, "ab") as f:
                        f.write((dumps(content) + "\n").encode("utf-8"))
            counts[item["type"]] += 1
        # Only folders that exist: a missing pathspec makes git add fail as a whole.
        folders = [self.BASE + "/" + m.rstrip("/") for m in self.MINE if (base / m).is_dir()]
        self.git("add", "--", *folders)
        if self.git("diff", "--cached", "--quiet", check=False).returncode != 0:
            words = [f"{k} {v} 件" for k, v in counts.items() if v]
            self.git("commit", "--quiet", "-m", "techo5-bridge: " + "、".join(words))
        problem = self.push()
        if problem:
            return 0, problem
        for path in items:
            path.unlink(missing_ok=True)
        return len(items), None

    def push(self):
        if self.git("push", "--quiet", "origin", "HEAD:" + self.BRANCH, check=False).returncode == 0:
            return None
        # Only our own unpushed commits, only in inbox/ and memo/, may be rebased, once.
        if self.git("fetch", "--quiet", "origin", self.BRANCH, check=False).returncode != 0:
            return "offline"
        changed = self.git("diff", "--name-only", "FETCH_HEAD...HEAD", check=False).stdout.decode().split()
        if any(not p.startswith(tuple(self.BASE + "/" + m for m in self.MINE)) for p in changed):
            return "outside"
        if self.git("rebase", "--quiet", "FETCH_HEAD", check=False).returncode != 0:
            self.git("rebase", "--abort", check=False)
            return "conflict"
        if self.git("push", "--quiet", "origin", "HEAD:" + self.BRANCH, check=False).returncode != 0:
            return "rejected"
        return None

    # Reading Muse's outbox, by id, never by byte offset.
    def poll_outbox(self, now=None):
        """Returns (new posts, problem, broken line count)."""
        try:
            self.git("pull", "--ff-only", "--quiet", "origin", self.BRANCH)
        except Exception:
            return [], "offline", 0
        seen_path = self.state / "outbox-seen.json"
        seen = set(json.loads(seen_path.read_text(encoding="utf-8"))) if seen_path.exists() else set()
        found, broken = [], 0
        for path in sorted((self.clone / self.BASE / "outbox").glob("outbox-????-??.jsonl"))[-2:]:
            raw = path.read_bytes()
            complete = raw[:raw.rfind(b"\n") + 1]  # an unfinished last line waits for the next poll
            for line in complete.split(b"\n"):
                if not line.strip():
                    continue
                post = outbox_post(line)
                if post is None:
                    broken += 1
                elif post["id"] not in seen:
                    seen.add(post["id"])
                    found.append(post)
        if found:
            write_atomic(seen_path, dumps(sorted(seen)).encode("utf-8"))
        return found, ("broken" if broken else None), broken

    def cc_requests(self):
        """Requests Muse left in cc-inbox/ (read only; call after poll_outbox pulled).
        Used only when the owner turns cc_vault_import on. Returns (posts, rejected)."""
        found, rejected = [], 0
        folder = self.clone / self.BASE / "cc-inbox"
        for path in sorted(folder.glob("*.json")) if folder.is_dir() else []:
            try:
                post = json.loads(path.read_bytes().decode("utf-8-sig")) if path.stat().st_size <= MAX_DROP else None
            except (OSError, ValueError):
                post = None
            if valid_post(post) and post["from"] == "muse" and post["kind"] == "chat":
                found.append(post)
            else:
                rejected += 1
        return found, rejected


def outbox_post(line):
    """One outbox line: id required, from muse, kind chat|event|reminder (default chat),
    ts as Muse wrote it."""
    try:
        value = json.loads(line)
    except ValueError:
        return None
    if not isinstance(value, dict) or value.get("from", "muse") != "muse":
        return None
    kind = value.get("kind", "chat")
    text = value.get("text")
    if not isinstance(text, str) or not text.strip() or kind not in KINDS["muse"]:
        return None
    post = {"id": value.get("id"), "ts": value.get("ts"), "from": "muse", "kind": kind, "text": clip(text)}
    return post if valid_post(post) else None


class A1Watch:
    """Phase 3C: the A1 mini monitor's local copy (monitor_local/status.json, rewritten
    every 15 s) becomes short timeline events through bridge-drop. Read only: the
    monitor and its settings are never touched. Only the job name and the state go out.

    The last state is kept in bridge-data/a1-state.json, so repeats and restarts post
    nothing twice. The first run ever only remembers what it sees."""

    STARTED = {"PREPARE", "RUNNING", "SLICING", "PAUSE"}  # a pause and its resume are one print
    STALE = 120  # seconds: an older copy means the monitor is not running
    TEXT = {"start": "印刷を始めました: ", "finish": "印刷が終わりました: ", "fail": "印刷が止まりました: "}

    def __init__(self, source=None, state=None):
        self.source = Path(source) if source else Path.home() / "tools" / "bambu" / "monitor_local" / "status.json"
        self.state = Path(state) if state else ROOT / "bridge-data" / "a1-state.json"

    def read(self, now):
        try:
            value = json.loads(self.source.read_text(encoding="utf-8"))
            printer = value["printer"]
            updated = parse_stamp(value.get("updated_at"))
        except (OSError, ValueError, KeyError, TypeError):
            return None
        if not isinstance(printer, dict) or updated is None or (now - updated).total_seconds() > self.STALE:
            return None
        state = printer.get("state")
        job = printer.get("job_name") or "名前なし"
        failed = state == "FAILED" or (state in self.STARTED and printer.get("print_error") not in (0, None))
        return ("FAILED" if failed else state), str(job)[:80]

    def remembered(self):
        try:
            value = json.loads(self.state.read_text(encoding="utf-8"))
            return value.get("state"), value.get("job")
        except (OSError, ValueError, AttributeError):
            return None

    def poll(self, now=None):
        """The events to post now, each as (kind, text)."""
        now = now or datetime.now(JST)
        seen = self.read(now)
        if seen is None or seen[0] in (None, "OFFLINE"):
            return []  # nothing known; an offline printer keeps its last state
        state, job = seen
        last = self.remembered()
        if last == (state, job):
            return []
        write_atomic(self.state, dumps({"state": state, "job": job}).encode("utf-8"))
        if last is None:
            return []  # first run: only remember
        was, was_job = last
        same_print = was_job == job and was in self.STARTED
        if state in self.STARTED:
            kind = None if same_print else "start"
        elif state == "FINISH":
            kind = "finish"
        elif state == "FAILED":
            kind = "fail"
        else:
            kind = None  # IDLE and anything else
        return [(kind, self.TEXT[kind] + job)] if kind else []


class WakeLog:
    """Phase 3B: one line per wake word turn in wakeword-YYYY-MM.jsonl, beside the
    timeline but never in it. No words and no audio: time, score, how it ended, where
    it went. Mistaken wakes are counted from here."""

    OUTCOMES = ("routed", "empty", "cancelled")
    DESTS = ("muse", "cc", "memo", "remind", "schedule", "none")

    def __init__(self, folder=None):
        self.folder = Path(folder) if folder else ROOT / "bridge-data"
        self.lock = threading.Lock()

    def write(self, score, outcome, dest="none", now=None):
        if outcome not in self.OUTCOMES or dest not in self.DESTS:
            raise ValueError("wake log value")
        now = now or datetime.now(JST)
        line = {"ts": stamp(now), "score": round(float(score), 2), "outcome": outcome, "dest": dest}
        with self.lock:
            self.folder.mkdir(parents=True, exist_ok=True)
            with open(self.folder / ("wakeword-" + stamp(now)[:7] + ".jsonl"), "ab") as f:
                f.write((dumps(line) + chr(10)).encode("utf-8"))
                f.flush()
                os.fsync(f.fileno())
        return line


def wake_dest(dest, hint):
    """The wake log's name for where a turn went."""
    if dest == "muse" and hint in ("reminder", "schedule"):
        return "remind" if hint == "reminder" else "schedule"
    return dest if dest in ("muse", "cc", "memo") else "none"


class Hub:
    """Ties the pieces together for voice_bridge: what to do with a sentence, and the
    messages that go to the device."""

    def __init__(self, timeline=None, drop=None, cc=None, vault=None, cc_import=False, a1=None):
        self.timeline = timeline or Timeline()
        self.drop = drop or DropInbox()
        self.cc = cc or CCInbox()
        self.vault = vault
        self.cc_import = cc_import is True  # Vault cc-inbox/ to the local inbox: off unless the owner allows it
        self.outgoing = deque()  # messages for the device; voice_bridge pops and sends them
        self.reported_unsent = 0
        self.broken_seen = 0
        self.last_hint = None
        self.wakelog = WakeLog(self.timeline.folder)
        self.a1 = a1  # phase 3C: an A1Watch, or None

    def post(self, post):
        self.timeline.append(post)
        self.outgoing.append({"op": "timeline_post", "post": post})

    def drain(self):
        out = []
        while True:
            try:
                out.append(self.outgoing.popleft())
            except IndexError:
                return out

    def sync_message(self):
        return {"op": "timeline_sync", "posts": self.timeline.recent()}

    def utterance(self, text, now=None, wake=False):
        """Returns the destination. Only keyword sentences are recorded. A turn the
        wake word opened (phase 3B) is never pasted: without a keyword it goes to Muse."""
        dest, hint, body = route(text)
        if wake and dest == "paste":
            dest, hint, body = "muse", "chat", text.strip()
        self.last_hint = hint
        if dest == "paste":
            self.outgoing.append({"op": "route_notice", "dest": "paste", "text": ""})
            return dest
        kind = "memo" if dest == "memo" else "chat"
        post = make_post("user", kind, body, now)
        self.post(post)
        if dest == "memo":
            if self.vault:
                self.vault.queue_memo(post)
            self.post(make_post("system", "event", "記録しました", now))
        elif dest == "muse" and self.vault:
            self.vault.queue_inbox(post, hint)
        elif dest == "cc":
            self.cc.put(post, turn="wake" if wake else "ptt")
        self.outgoing.append({"op": "route_notice", "dest": dest, "text": post["text"]})
        return dest

    def take_drops(self, now=None):
        for post in self.drop.take(now):
            self.post(post)

    def watch_a1(self, now=None):
        """Phase 3C: A1 mini changes go through bridge-drop like any dropped event."""
        if self.a1 is None:
            return
        for kind, text in self.a1.poll(now):
            self.drop.put(text, now)
            log("a1 " + kind)

    def take_cc_results(self, now=None):
        for post in self.cc.take_results(now):
            self.post(post)

    def import_cc(self, now=None):
        if not (self.cc_import and self.vault):
            return
        posts, rejected = self.vault.cc_requests()
        if rejected:
            log(f"cc-inbox skipped {rejected} files")
        added = sum(1 for post in posts if self.cc.put(post, source="vault"))
        if added:
            self.post(make_post("system", "event", f"cc への依頼が Vault から {added} 件届きました", now))

    def vault_round(self, now=None):
        """Send pending items, then read the outbox. Runs in a worker thread."""
        if not self.vault:
            return
        try:
            _, problem = self.vault.flush()
        except Exception:
            problem = "error"
        if problem:
            log("vault send " + problem)
        unsent = self.vault.unsent()
        if unsent != self.reported_unsent:
            self.reported_unsent = unsent
            self.post(make_post("system", "event", f"Vault へ未送信 {unsent} 件" if unsent else "Vault へ送信できました", now))
        try:
            found, problem, broken = self.vault.poll_outbox(now)
        except Exception:
            found, problem, broken = [], "error", 0
        if problem == "broken" and broken != self.broken_seen:
            log(f"outbox skipped {broken} broken lines")
        self.broken_seen = broken
        for post in found:
            self.post(post)
        if problem not in ("offline", "error"):
            try:
                self.import_cc(now)
            except Exception:
                log("cc import failed")

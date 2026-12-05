"""TECHO5 phase 3B: record the owner's own voice, on the device microphone, to train
the wake word. Off unless the owner turns it on, and only for a while.

    python wake_record.py start muse [minutes]      say only the wake word, once per F8
    python wake_record.py start negative [minutes]  talk as usual (not the wake word)
    python wake_record.py stop
    python wake_record.py status                    clips so far, per label

While it is on, each F8 clip is saved as a 16 kHz mono WAV under
%LOCALAPPDATA%\\YZRS-TECHO5\\wake-train\\<label>\\ instead of being transcribed: no
text, no paste, nothing on the timeline. The usual rule that PTT audio is never
written to a file is lifted only here, by the owner's decision of 2026-12-05.
Standard library only.
"""
import json
import sys
import wave
from datetime import datetime, timedelta
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import timeline_bridge as tb  # noqa: E402

LABELS = ("muse", "negative")
MAX_MINUTES = 120


class Recorder:
    def __init__(self, root=None):
        self.root = Path(root) if root else tb.ROOT / "wake-train"
        self.flag = self.root / "record.json"

    def mode(self, now=None):
        """The label being recorded, or None. Read on every clip, so start and stop
        take effect without restarting the PTT client."""
        try:
            value = json.loads(self.flag.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return None
        until = tb.parse_stamp(value.get("until")) if isinstance(value, dict) else None
        label = value.get("label") if isinstance(value, dict) else None
        if label not in LABELS or until is None or (now or datetime.now(tb.JST)) >= until:
            return None
        return label

    def active(self, now=None):
        return self.mode(now) is not None

    def save(self, pcm, now=None):
        label = self.mode(now)
        if label is None:
            return None
        now = now or datetime.now(tb.JST)
        folder = self.root / label
        folder.mkdir(parents=True, exist_ok=True)
        path = folder / (tb.file_stamp(tb.stamp(now)) + "_" + tb.new_ulid(now.timestamp())[-6:] + ".wav")
        tmp = path.with_name("." + path.name + ".tmp")
        with wave.open(str(tmp), "wb") as w:
            w.setnchannels(1)
            w.setsampwidth(2)
            w.setframerate(16000)
            w.writeframes(pcm)
        tmp.replace(path)
        print(f"RECORDED {label} {self.count(label)}", flush=True)
        return path

    def count(self, label):
        folder = self.root / label
        return len(list(folder.glob("*.wav"))) if folder.is_dir() else 0

    def start(self, label, minutes=30, now=None):
        if label not in LABELS:
            raise ValueError("label")
        minutes = max(1, min(int(minutes), MAX_MINUTES))
        now = now or datetime.now(tb.JST)
        until = tb.stamp(now + timedelta(minutes=minutes))
        tb.write_atomic(self.flag, json.dumps({"label": label, "until": until}).encode("utf-8"))
        return until

    def stop(self):
        self.flag.unlink(missing_ok=True)


def main(argv=None, root=None):
    argv = sys.argv[1:] if argv is None else argv
    r = Recorder(root)
    if argv[:1] == ["start"] and len(argv) in (2, 3) and argv[1] in LABELS:
        until = r.start(argv[1], int(argv[2]) if len(argv) == 3 else 30)
        print(f"recording {argv[1]} until {until}")
    elif argv == ["stop"]:
        r.stop()
        print("recording off")
    elif argv == ["status"]:
        print(json.dumps({"recording": r.mode(), **{label: r.count(label) for label in LABELS}}))
    else:
        print(__doc__, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(encoding="utf-8")
    sys.exit(main())

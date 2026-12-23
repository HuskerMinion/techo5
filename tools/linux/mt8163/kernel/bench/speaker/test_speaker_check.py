#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""speaker-check against a make-believe codec, amplifier line, jack and microphones. No sound is played."""
import hashlib
import json
import math
import os
import random
import re
import signal
import struct
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent
AMP = "Ext_Speaker_Amp_Switch"
REGS = ("02 03 05 19 29 2a 45 4f 52 53 61 63 65 66 73 80 c0 c1 ff").split()


# ---- the unit: this file, called as amixer, aplay, arecord or killall
def now():
    return float(open("/proc/uptime").read().split()[0])


class Unit:
    def __init__(self, d):
        self.d = Path(d)
        self.fault = os.environ.get("FAULT", "")

    def ctl(self, name, default="0"):
        p = self.d / "ctl" / name
        return p.read_text() if p.exists() else default

    def running(self):
        return "RUNNING" in (self.d / "play").read_text()

    def on(self, name):
        return self.ctl(name, "off").split(",")[0] == "on"

    def refresh(self):
        """The probe's line, as the driver and chip would have it."""
        out = self.ctl("line", "1")
        run, reg = self.running(), dict.fromkeys(REGS, 0)
        jack = self.ctl("jack") == "1"
        vol = lambda n: 0x27 - int(self.ctl(n).split(",")[0])
        dac = int(self.ctl("DAC1 Playback Volume").split(",")[0])
        reg["03"] = 0x0101 * (vol("OUT Playback Volume") | (0 if self.on("OUT Channel Switch") else 0x40)
                              | (0 if run and self.on("LOUT MIX OUTVOL L Switch") else 0x80))
        hp = run and jack and self.on("HPO MIX HPVOL Switch")
        reg["02"] = 0x0101 * (vol("HP Playback Volume") | (0 if self.on("HPVOL Playback Switch") else 0x40) | (0 if hp else 0x80))
        reg["05"] = 0 if self.fault == "single-ended" else 0x8000
        reg["19"] = 0x0101 * dac
        reg["2a"] = 0x1010 if hp else 0x3131 if self.on("Stereo DAC MIXL DAC L1 Switch") else 0x7373
        reg["45"] = 0x4000 if self.on("HPO MIX HPVOL Switch") else 0x6000
        reg["53"] = 0xC000 if self.on("LOUT MIX OUTVOL L Switch") else 0xF000
        reg["ff"] = 0x6281
        line = "mode=0 dir=out out=%s in=%s" % (out, out) + "".join(" r%s=0x%04x" % (r, reg[r]) for r in REGS) + "\n"
        tmp = self.d / ("probe.%d" % os.getpid())
        tmp.write_text(line)
        tmp.rename(self.d / "probe")

    def log(self, *a):
        with open(self.d / "events", "a") as f:
            f.write(json.dumps([now(), *a]) + "\n")

    def events(self):
        return [json.loads(x) for x in (self.d / "events").read_text().splitlines()]


def as_unit(cmd, args):
    u = Unit(os.environ["UNIT"])
    if cmd == "amixer":
        name = next(a for a in args if a.startswith("name="))[5:]
        if "cget" in args:
            print("numid=1,iface=MIXER,name='%s'\n  ; type=X\n  : values=%s" % (
                name, u.ctl(name, "off,off" if name.endswith("Playback Switch") or name == "OUT Channel Switch" else "off")))
            return 0
        v = args[-1]
        if name == AMP:
            (u.d / "ctl" / name).write_text({"On": "1", "Off": "0"}[v])
            if not (v == "On" and u.fault == "stuck-on" and u.ctl("line") == "0"):
                (u.d / "ctl" / "line").write_text({"On": "1", "Off": "0"}[v])
            u.log("amp", v)
        else:
            pair = name.endswith("Playback Switch") or name == "OUT Channel Switch" or name.endswith("Volume")
            assert pair == ("," in v), "%s set to %s" % (name, v)
            (u.d / "ctl" / name).write_text(v)
            if u.fault == "wrong-level" and name == "DAC1 Playback Volume" and v == "21,21":
                (u.d / "jump").write_text("")
        u.refresh()
        return 0
    if cmd == "killall":
        try:
            os.kill(int((u.d / "aplay.pid").read_text()), signal.SIGTERM)
        except (OSError, ValueError):
            return 1
        return 0
    if cmd == "aplay":
        data = Path(args[-1]).read_bytes() if args[-1].endswith(".raw") else sys.stdin.buffer.read()

        def stop(*_):
            (u.d / "play").write_text("closed\n")
            u.refresh()
            u.log("play", "killed" if _ else "end")
            os._exit(1 if _ else 0)
        signal.signal(signal.SIGTERM, stop)
        (u.d / "aplay.pid").write_text(str(os.getpid()))
        (u.d / "play").write_text("state: RUNNING\n")
        u.refresh()
        u.log("play", "start", any(data), int(u.ctl("DAC1 Playback Volume").split(",")[0]))
        end = now() + len(data) / 192000
        if (u.d / "jump").exists():
            time.sleep(0.8)
            (u.d / "ctl" / "DAC1 Playback Volume").write_text("175,175")
            u.refresh()
        while now() < end:
            time.sleep(0.02)
        stop()
    if cmd == "arecord":
        secs = int(args[args.index("-d") + 1])
        t0 = now()
        (u.d / "rec").write_text("state: RUNNING\n")
        while now() < t0 + secs:
            time.sleep(0.02)
        ev = u.events()
        start, dac = [(e[0], e[4]) for e in ev if e[1:3] == ["play", "start"]][-1]
        amp = [e for e in ev if e[1] == "amp" and e[0] >= start]
        on = amp and amp[0][2] == "Off"
        loud = dac >= int(os.environ.get("HEAR_AT", "21")) and (on or u.fault == "other-way")
        rnd, out = random.Random(1), bytearray()
        for i in range(secs * 16000):
            t = t0 + i / 16000 - start
            s = math.sin(2 * math.pi * i / 16) if 2.0 <= t < 3.0 else 0
            for lvl in (3000 if loud else 0, 3000 if loud else 0, 300000, 300000):
                out += struct.pack("<i", int(lvl * s) + rnd.randint(-900, 900))[:3]
        Path(args[-1]).write_bytes(out)
        (u.d / "rec").write_text("closed\n")
        return 0
    raise SystemExit("unknown " + cmd)


# ---- the tests
def run(mode, fault="", steps=None, hear_at=21, muted=0, uptime=250, state="ok", kill_after=None, jack=None):
    with tempfile.TemporaryDirectory(prefix="techo5-spkchk-") as td:
        d = Path(td)
        (d / "ctl").mkdir()
        (d / "bin").mkdir()
        for c in ("amixer", "aplay", "arecord", "killall"):
            (d / "bin" / c).write_text('#!/bin/sh\nexec "%s" "%s" --unit %s "$@"\n' % (sys.executable, HERE / "test_speaker_check.py", c))
            (d / "bin" / c).chmod(0o755)
        for f, v in (("play", "closed\n"), ("rec", "closed\n"), ("cards", " 0 [mt8163checkers ]\n"), ("events", ""),
                     ("gating", "%d\n" % muted), ("speaker-state", state + "\n"), ("ctl/jack", "0"), ("ctl/DAC1 Playback Volume", "175,175")):
            (d / f).write_text(v)
        subprocess.run([sys.executable, str(HERE / "make-tone.py"), str(d / "speaker-tone.raw")], check=True)
        h = hashlib.sha256((d / "speaker-tone.raw").read_bytes()).hexdigest()
        (d / "speaker-tone.sha256").write_text(h + "  speaker-tone.raw\n")
        t = (HERE / "speaker-check").read_text()
        for a, b in (("/sys/module/techo5_spk_probe/parameters/state", f"{d}/probe"),
                     ("/sys/class/switch/h2w/state", f"{d}/ctl/jack"), ("/sys/devices/platform/amazon-gating/state", f"{d}/gating"),
                     ("/proc/asound/cards", f"{d}/cards"), ("/proc/asound/card0/pcm0p/sub0/status", f"{d}/play"),
                     ("/proc/asound/card0/pcm1c/sub0/status", f"{d}/rec"), ("cut -d. -f1 /proc/uptime", f"echo {uptime}")):
            assert a in t, a
            t = t.replace(a, b)
        t = re.sub(r"/run\b", str(d), t)
        if steps:
            t = re.sub(r'^STEPS=.*$', 'STEPS="%s"' % steps, t, count=1, flags=re.M)
        t = t.replace("JACK_WAIT=120", "JACK_WAIT=4")
        (d / "speaker-check").write_text(t)
        env = dict(os.environ, PATH=f"{d}/bin:" + os.environ["PATH"], UNIT=str(d), FAULT=fault, HEAR_AT=str(hear_at))
        u = Unit(d)
        u.refresh()
        with open(d / "log", "w") as log:
            p = subprocess.Popen(["sh", str(d / "speaker-check"), mode], env=env, stdout=log, stderr=log)
            if kill_after:
                while not any(e[1:3] == ["amp", "Off"] for e in u.events()):
                    time.sleep(0.05)
                    assert p.poll() is None, (d / "log").read_text()
                p.kill()
                p.wait()
                time.sleep(kill_after)
            for want, after in jack or ():
                while after not in (d / "log").read_text() and p.poll() is None:
                    time.sleep(0.1)
                (d / "ctl/jack").write_text(want)
            rc = p.wait(timeout=180)
        return rc, (d / "log").read_text(), u.events(), (d / "ctl/line").read_text() if (d / "ctl/line").exists() else "1", \
            (d / "play").read_text()


def amp_spans(ev):
    """Each time the amplifier was on: (seconds on, seconds after its stream started, seconds before its end)."""
    spans, on, start = [], None, None
    for e in ev:
        if e[1:3] == ["play", "start"]:
            start = e[0]
        elif e[1] == "amp" and e[2] == "Off":
            assert on is None and start is not None, ev
            on = e[0]
        elif e[1] == "amp" and on is not None:
            spans.append((e[0] - on, on - start, e[0] - start))
            on = None
    assert on is None, ev
    return spans


def test_silent():
    rc, log, ev, line, _ = run("silent")
    assert rc == 0 and "RESULT: GOOD (silent)" in log, log
    assert ev[0][1:] == ["amp", "On"], "the amplifier goes off before anything else"
    assert not any(e[1] == "play" or e[2] == "Off" for e in ev) and line == "1", ev
    rc, log, *_ = run("silent", fault="single-ended")
    assert rc == 1 and "register r05 is 0x0000" in log, log


def test_tone_heard():
    rc, log, ev, line, play = run("tone", steps="0 21 43")
    assert rc == 0 and "speaker heard at DAC1 raw 21" in log and "RESULT: GOOD (tone)" in log, log
    levels = [e[4] for e in ev if e[1:3] == ["play", "start"]]
    assert levels == [0, 21, 21, 21], levels  # quiet, heard, once more, and with the amplifier off
    spans = amp_spans(ev)
    assert len(spans) == 3 and line == "1" and "closed" in play, (spans, line, play)
    for on, after, until in spans:
        assert on <= 3.5 and 0 < after < 1.9 and 3.0 < until < 3.7, spans
    assert "-124.2 dB in all" in log and "-132.1 dB in all" in log, log


def test_tone_not_heard():
    rc, log, ev, line, _ = run("tone", steps="0 21", hear_at=999)
    assert rc == 1 and "nothing heard up to the cap" in log and line == "1", log
    rc, log, *_ = run("tone", fault="other-way", steps="21")
    assert rc == 1 and "heard with the amplifier off too" in log, log


def test_tone_refused():
    for kw, why in (({"muted": 1}, "microphones are muted"), ({"uptime": 90}, "uptime 90 s"), ({"uptime": 500}, "uptime 500 s"),
                    ({"state": "refused"}, "silent check did not pass"), ({"fault": "single-ended"}, "register r05"),
                    ({"steps": "176"}, "above the cap")):
        rc, log, ev, line, _ = run("tone", **kw)
        assert rc == 1 and why in log and line == "1", (kw, log)
        assert not any(e[1] == "play" or e[2] == "Off" for e in ev), (kw, ev)


def test_guard():
    # a level that jumps above the step: the guard stops the stream and turns the amplifier off
    rc, log, ev, line, play = run("tone", fault="wrong-level", steps="21")
    assert rc == 1 and "is above 21" in log and line == "1" and "closed" in play, log
    # the script killed outright with the amplifier on: the guard turns it off within a second
    rc, log, ev, line, play = run("tone", steps="21", kill_after=1.5)
    assert line == "1" and "closed" in play and any(e[1:] == ["play", "killed"] for e in ev), (ev, line, play)
    # a line that does not go off again is reported, never good
    rc, log, *_ = run("tone", fault="stuck-on", steps="21")
    assert rc == 1 and "NOT GOOD" in log and "did not go high again" in log, log


def test_jack():
    rc, log, ev, line, _ = run("jack", jack=(("1", "WAITING: plug"), ("0", "WAITING: pull")))
    assert rc == 0 and "RESULT: GOOD (jack)" in log and line == "1", log
    assert not any(e[1:3] == ["amp", "Off"] for e in ev), "the amplifier stays off"
    assert [e[3] for e in ev if e[1:3] == ["play", "start"]] == [False], "only silence is played"
    rc, log, *_ = run("jack")
    assert rc == 1 and "the jack never read 1" in log, log


def test_tone_file():
    ns = {"__name__": "tone"}
    exec((HERE / "make-tone.py").read_text(), ns)
    v = struct.unpack("<%dh" % (len(ns["tone"]()) // 2), ns["tone"]())
    assert max(map(abs, v)) == 3276 and v[0::2] == v[1::2], "peak -20 dBFS, both channels the same"
    assert not any(v[:2 * 96000]) and not any(v[-2 * 33600:]) and len(v) == 2 * (96000 + 48000 + 33600)


if __name__ == "__main__":
    if len(sys.argv) > 2 and sys.argv[1] == "--unit":
        sys.exit(as_unit(sys.argv[2], sys.argv[3:]))
    tests = [f for n, f in sorted(globals().items()) if n.startswith("test_")]
    with ThreadPoolExecutor(4) as ex:
        done = [(f.__name__, ex.submit(f)) for f in tests]
    bad = 0
    for n, r in done:
        e = r.exception()
        print("%s: %s" % ("FAIL" if e else "PASS", n) + (" %s" % (e,) if e else ""))
        bad += bool(e)
    sys.exit(1 if bad else 0)

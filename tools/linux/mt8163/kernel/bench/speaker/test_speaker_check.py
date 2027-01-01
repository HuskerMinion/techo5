#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""speaker-check against a make-believe codec, amplifier line, jack and microphones, and what bench/init
does around it (leaving, dropbear). No sound is played."""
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
        self.crown = os.environ.get("BOARD") == "crown"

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
        # single-ended is crown's own way (Amazon's hw_mode 0), and there GPIO1 follows the line-out (amp_control 1)
        reg["05"] = 0 if self.crown != (self.fault == "single-ended") else 0x8000
        reg["c1"] = 6 if self.crown and not reg["03"] & 0x8080 and self.fault != "gpio1-low" else 4
        reg["c1"] = {"gpio1-high": 6, "gpio1-inverted": reg["c1"] | 1, "gpio1-jack": 6 if hp else 4}.get(self.fault, reg["c1"])
        reg["19"] = 0x0101 * dac
        reg["2a"] = 0x1010 if hp else 0x3131 if self.on("Stereo DAC MIXL DAC L1 Switch") else 0x7373
        if self.crown:
            reg["2a"] &= ~0x2121
            if self.fault == "gain-later" and (self.d / "ctl/line").exists() and out == "0":
                reg["2a"] |= 0x2020
        reg["45"] = 0x4000 if self.on("HPO MIX HPVOL Switch") else 0x6000
        reg["53"] = 0xC000 if self.on("LOUT MIX OUTVOL L Switch") else 0xF000
        reg["ff"] = 0x6281
        line = "mode=0 dir=out out=%s in=%s" % (out, out) + "".join(" r%s=0x%04x" % (r, reg[r]) for r in REGS) + "\n"
        if (self.d / "blind").exists():  # the codec cannot be read
            line = re.sub(r"(r..)=0x[0-9a-f]{4}", r"\1=error", line)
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
            if name == "OUT Channel Switch" and v == "on,on" and os.environ.get("LATE"):
                (u.d / "uptime").write_text(os.environ["LATE"])  # time passes before the first tone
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
        assert args[args.index("-c") + 1] == ("6" if u.crown else "4"), args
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
            mic = 3000 if loud else 0
            for lvl in (mic, mic, *((0, 0) if u.crown else ()), 300000, 300000):
                out += struct.pack("<i", int(lvl * s) + rnd.randint(-900, 900))[:3]
        Path(args[-1]).write_bytes(out)
        (u.d / "rec").write_text("closed\n")
        return 0
    raise SystemExit("unknown " + cmd)


# ---- the tests
# Stands in for "sleep": the codec stops answering for the wait after the last tone, for good or for a moment.
SLEEP = """#!/bin/sh
if [ "$1" = 6 ]; then
	[ "$FAULT" != gpio1-after ] || sed -i 's/ rc1=0x0004/ rc1=0x0006/' "$UNIT/probe"
	case "$FAULT" in blind-after | glitch-after)
		: > "$UNIT/blind"; amixer -q -c 0 cset name=Ext_Speaker_Amp_Switch On; /bin/sleep 1
		[ "$FAULT" = blind-after ] || { rm "$UNIT/blind"; amixer -q -c 0 cset name=Ext_Speaker_Amp_Switch On; } ;;
	esac
fi
exec /bin/sleep "$@"
"""


def run(mode, fault="", steps=None, hear_at=21, muted=0, uptime=250, state="ok", kill_after=None, jack=None,
        late=None, no_guard_ok=False, board="checkers"):
    with tempfile.TemporaryDirectory(prefix="techo5-spkchk-") as td:
        d = Path(td)
        (d / "ctl").mkdir()
        (d / "bin").mkdir()
        for c in ("amixer", "aplay", "arecord", "killall"):
            (d / "bin" / c).write_text('#!/bin/sh\nexec "%s" "%s" --unit %s "$@"\n' % (sys.executable, HERE / "test_speaker_check.py", c))
            (d / "bin" / c).chmod(0o755)
        (d / "bin" / "sleep").write_text(SLEEP)
        (d / "bin" / "sleep").chmod(0o755)
        (d / "uptime").write_text(str(uptime))
        for f, v in (("play", "closed\n"), ("rec", "closed\n"), ("cards", " 0 [mt8163%s ]\n" % board), ("events", ""),
                     ("gating", "%d\n" % muted), ("speaker-state", state + "\n"), ("ctl/jack", "0"), ("ctl/DAC1 Playback Volume", "175,175")):
            (d / f).write_text(v)
        subprocess.run([sys.executable, str(HERE / "make-tone.py"), str(d / "speaker-tone.raw")], check=True)
        h = hashlib.sha256((d / "speaker-tone.raw").read_bytes()).hexdigest()
        (d / "speaker-tone.sha256").write_text(h + "  speaker-tone.raw\n")
        t = (HERE / "speaker-check").read_text()
        for a, b in (("/sys/module/techo5_spk_probe/parameters/state", f"{d}/probe"),
                     ("/sys/class/switch/h2w/state", f"{d}/ctl/jack"), ("/sys/devices/platform/amazon-gating/state", f"{d}/gating"),
                     ("/proc/asound/cards", f"{d}/cards"), ("/proc/asound/card0/pcm0p/sub0/status", f"{d}/play"),
                     ("/proc/asound/card0/pcm1c/sub0/status", f"{d}/rec"), ("cut -d. -f1 /proc/uptime", f"cat {d}/uptime")):
            assert a in t, a
            t = t.replace(a, b)
        t = re.sub(r"/run\b", str(d), t)
        if steps:
            t = re.sub(r'^STEPS=.*$', 'STEPS="%s"' % steps, t, count=1, flags=re.M)
        t = t.replace("JACK_WAIT=120", "JACK_WAIT=4")
        if no_guard_ok:  # leaves the script's own register check on its own
            t, n = re.subn(r"^guard_ok\(\) \{.*$", "guard_ok() { return 0; }", t, flags=re.M)
            assert n == 1
        (d / "speaker-check").write_text(t)
        env = dict(os.environ, PATH=f"{d}/bin:" + os.environ["PATH"], UNIT=str(d), FAULT=fault, HEAR_AT=str(hear_at), LATE=str(late or ""), BOARD=board)
        u = Unit(d)
        u.fault, u.crown = fault, board == "crown"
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


def test_crown():
    """crown: single-ended, 0 dB in the mixer, six channels, and the codec's GPIO1 high only while the line-out plays"""
    with ThreadPoolExecutor(10) as ex:
        silent, tone, jack, low, wired, high, inverted, after, jack_high, gain = [ex.submit(run, m, board="crown", **kw) for m, kw in (
            ("silent", {}), ("tone", {"steps": "0 21"}), ("jack", {"jack": (("1", "WAITING: plug"), ("0", "WAITING: pull"))}),
            ("tone", {"steps": "21", "fault": "gpio1-low"}), ("silent", {"fault": "single-ended"}),
            ("silent", {"fault": "gpio1-high"}), ("silent", {"fault": "gpio1-inverted"}),
            ("tone", {"steps": "21", "fault": "gpio1-after"}),
            ("jack", {"fault": "gpio1-jack", "jack": (("1", "WAITING: plug"), ("0", "WAITING: pull"))}),
            ("tone", {"steps": "21", "fault": "gain-later"}))]
    rc, log, ev, line, _ = silent.result()
    assert rc == 0 and "(rc1): 0x0004, low" in log and line == "1" and not any(e[1] == "play" for e in ev), log
    rc, log, ev, line, _ = tone.result()
    assert rc == 0 and "speaker heard at DAC1 raw 21" in log and line == "1", log
    # 6 dB more than checkers at the same step: both inputs of the mixer are at 0 dB
    assert "-126.1 dB in all" in log and "-118.2 dB in all" in log and "loopback -28.9" in log, log
    rc, log, ev, line, _ = jack.result()
    assert rc == 0 and line == "1" and not any(e[1:3] == ["amp", "Off"] for e in ev), log
    # GPIO1 does not follow: refused before the amplifier is ever turned on
    rc, log, ev, line, _ = low.result()
    assert rc == 1 and "register rc1 is 0x0004, wanted 0x0006" in log and not any(e[1:3] == ["amp", "Off"] for e in ev), log
    # a wrong register: never good
    for job, why in ((wired, "register r05 is 0x8000"), (high, "register rc1 is 0x0006, wanted 0x0004"),
                     (inverted, "register rc1 is 0x0005, wanted 0x0004"), (after, "register rc1 is 0x0006, wanted 0x0004"),
                     (jack_high, "register rc1 is 0x0006, wanted 0x0004"), (gain, "the guard: mixer gain")):
        rc, log, ev, line, _ = job.result()
        assert rc == 1 and why in log and "RESULT: GOOD" not in log and line == "1", (why, log)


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


def test_unreadable_after_the_tone():
    # an unreadable register is -1, every bit set: it must never count as muted
    rc, log, *_ = run("tone", fault="blind-after", steps="21", no_guard_ok=True)
    assert rc == 1 and "register r03 is error" in log and "RESULT: GOOD" not in log, log


def test_guard_after_the_tone():
    # the chip stops answering while waiting for the power down and is back again: only the guard saw it
    rc, log, _, line, _ = run("tone", fault="glitch-after", steps="21")
    assert rc == 1 and "the guard: the chip cannot be read" in log and "RESULT: GOOD" not in log and line == "1", log


def test_tone_too_late():
    rc, log, ev, line, _ = run("tone", steps="21", late=561)
    assert rc == 1 and "too late in this start" in log and line == "1", log
    assert not any(e[1] == "play" or e[2] == "Off" for e in ev), ev
    rc, log, *_ = run("tone", steps="21", late=560)
    assert rc == 0 and "RESULT: GOOD (tone)" in log, log


# ---- bench/init, the parts around speaker-check, with everything that could touch this computer replaced
INIT = HERE.parent / "init"
AMP_OFF = "chroot /rootfs amixer -q -c 0 cset name=Ext_Speaker_Amp_Switch On"


def init_part(first, last):
    t = INIT.read_text()
    a = t.index(first)
    return t[a:t.index(last, a) + len(last)]


def leave_part():
    part = init_part('CHROOT_MOUNTS=""\nSYS_PID=""\n', "\ncleanup_and_reboot() {")
    return part + init_part("\ncleanup_and_reboot() {", "\n}\n")[len("\ncleanup_and_reboot() {"):]


def in_init(d, part, board, marker):
    (d / "board").write_text(board + "\n")
    if marker:
        (d / "marker").write_text("x")
    return part.replace("-f /speaker-trial ]", f"-f {d}/marker ]").replace("cat /board", f"cat {d}/board").replace(
        "/proc/", f"{d}/proc/").replace("/run/dropbear", f"{d}/dropbear")


def leave(board="checkers", marker=True, rootfs=1, hung=False):
    with tempfile.TemporaryDirectory(prefix="techo5-spkinit-") as td:
        d = Path(td)
        for pid, cmd in (("1234", "sh\0/run/speaker-check\0tone\0"), ("1235", "wpa_supplicant\0")):
            (d / "proc" / pid).mkdir(parents=True)
            (d / "proc" / pid / "cmdline").write_text(cmd)
        (d / "proc/cmdline").write_text("x\n")
        (d / "bin").mkdir()
        (d / "bin/chroot").write_text('#!/bin/sh\necho "chroot $*" >> %s/events\n%s' % (d, "exec sleep 20\n" if hung else ""))
        (d / "bin/chroot").chmod(0o755)
        (d / "events").write_text("")
        stubs = f"""
ev() {{ echo "$*" >> {d}/events; }}
log() {{ :; }}; beat() {{ :; }}; pmsg_note() {{ :; }}; mountpoint() {{ return 1; }}; hold() {{ ev hold; }}
restore_boot_slot() {{ ev restore; }}; write_trial_report() {{ ev report; }}
killall() {{ ev killall; }}; timeout() {{ ev "timeout $*"; }}; umount() {{ ev umount; }}; mount() {{ ev mount; }}
stage() {{ exit 0; }}
# the made-up processes are only noted; a hung one does not even die of -9
kill() {{ case "$*" in *123[45]) ev "kill $*" ;; "-9 "*) [ -n "{'y' if hung else ''}" ] || command kill "$@" ;; *) command kill "$@" ;; esac; }}
WDT_PID=""; TTY_LOOP_PID=""; DATA_READY=0; ROOTFS_READY={rootfs}; TRIAL_IN_BOOT=1
RESTORE_STATE=restored; RESTORE_WANT=""; RESTORE_BSZ=""; RUN={d}
"""
        script = stubs + in_init(d, leave_part(), board, marker) + '\ncleanup_and_reboot "RETURN: test"\nexit 9\n'
        t0 = now()
        r = subprocess.run(["sh", "-c", script], env=dict(os.environ, PATH=f"{d}/bin:" + os.environ["PATH"]),
                           capture_output=True, text=True, timeout=60)
        assert r.returncode == 0, (r.returncode, r.stderr)
        return (d / "events").read_text().splitlines(), now() - t0


def test_init_leaves_with_the_amplifier_off():
    ev, _ = leave()
    assert ev == [AMP_OFF, "kill -TERM 1234", "restore", "report", "killall", AMP_OFF, "timeout 5 sync",
                  "timeout 5 umount /rootfs", "timeout 5 sync"], ev
    # every other board and trial leaves as before
    plain = ["restore", "report", "killall", "timeout 5 sync", "timeout 5 umount /rootfs", "timeout 5 sync"]
    assert leave(board="crown")[0] == ev, "crown leaves the same way"
    for kw in ({"board": "cronos"}, {"marker": False}, {"board": "crown", "marker": False}):
        ev, _ = leave(**kw)
        assert ev == plain, (kw, ev)
    ev, _ = leave(rootfs=0)
    assert not any(e.startswith(("chroot", "kill -")) for e in ev), ev
    # a mixer call that never returns costs a few seconds, and the reboot path goes on
    ev, took = leave(hung=True)
    assert ev.count(AMP_OFF) == 2 and "report" in ev and took < 15, (took, ev)


def test_init_dropbear_keepalive():
    part = init_part("\t# -F -E: stays in the foreground", "DB_PID=$!\n")
    for board, marker, want in (("checkers", True, True), ("crown", True, True), ("cronos", True, False), ("checkers", False, False)):
        with tempfile.TemporaryDirectory(prefix="techo5-spkdb-") as td:
            d = Path(td)
            script = 'chroot() { echo "$*" > %s/args; }\nDB_KEYS="-r KEY"\n%s%s\nwait\n' % (
                d, in_init(d, leave_part(), board, marker), in_init(d, part, board, marker))
            r = subprocess.run(["sh", "-c", script], capture_output=True, text=True)
            args = (d / "args").read_text().strip()
            keep = "-K 15 " if want else ""
            assert args == f"/rootfs dropbear -F -E -s -p 22 {keep}-r KEY -P /run/dropbear.pid".replace(
                "/run/dropbear", f"{d}/dropbear"), (board, marker, args, r.stderr)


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
    with ThreadPoolExecutor(8) as ex:  # they mostly wait
        done = [(f.__name__, ex.submit(f)) for f in tests]
    bad = 0
    for n, r in done:
        e = r.exception()
        print("%s: %s" % ("FAIL" if e else "PASS", n) + (" %s" % (e,) if e else ""))
        bad += bool(e)
    sys.exit(1 if bad else 0)

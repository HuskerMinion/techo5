#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check an MT8163 (rook) Android boot image made by pack.py.

    check-boot.py [--bench] [--system] [--baseline PATH] [--kernel-of OTHER.img] boot.img

Checks:
- Android boot header v0 fields against pack.py constants, zero padding, SHA-1 id,
  and 16 MiB partition limit.
- Release vs bench separation (Rules 11 and 12): default release images must not carry
  bench cmdline flags (rdinit=, loglevel=7, watchdog.open_timeout=, mtk_wdt.nowayout=,
  mt8163_earlyfb, initcall_debug, ...) and must carry an empty ramdisk (root directory only).
- No image at all, bench and diagnostic ones included, may carry earlycon or keep_bootcon
  (the 8250 earlycon faults on the MT6577 UART and stalled the Spot's second try), and an
  image with mt8163_earlyfb may not carry console=tty0 (it shut the screen console out).
- Every cpu node's enable-method is "mediatek,mt8163-smp" (plain "psci" leaves cores 1..3
  without power), and on the Show boards /aliases/mmc0 names the eMMC host.
- checkers and crown: the speaker amplifier enable (GPIO 35, low is on) is muxed output-high from the
  first pin setup; trial trees also hog it high, and in no other tree is that hog active.
- First-boot trial images of the Show boards (--bench): cpufreq.off=1 on the cmdline, the
  eMMC host capped at 52 MHz with no HS200/HS400 property, and no sound core in IKCONFIG.
  Their command line starts from pack.TRIAL_CMDLINE, carries a panic= of its own, and the
  watchdog rules (nowayout, 90 s open timeout) are in IKCONFIG, not on the command line.
- The header command line is no longer than the board's stock LK is known to take
  (pack.lk_header_cmdline_max: 268 on rook, 150 on the Show boards).
- Appended Image.gz + DTB layout: arm64 Image magic, uncompressed Image footprint
  (including .bss image_size) ends below stock BL31 (0x43000000), complete embedded
  IKCONFIG stream present (with IKCFG_ED trailer) and passing check-hardening.py
  against hardening-baseline-rook.json, valid FDT v17+ structure, and required stock LK
  DT properties (five rook /version values, /compatible contains "amazon,rook", /chosen/bootargs).
- Ramdisk gzip + newc cpio integrity (exact ./ prefix stripping, duplicate detection),
  non-overlap with kernel/BL31 and ram_console/ramoops, no SSH keys or proprietary
  Wi-Fi/BT firmware, and expected bench entries for --bench.
- --system (cronos, checkers, crown and rook): a release image carries the real release init
  (sysinit/init) instead of an empty ramdisk. Its ramdisk may hold only the known entries (init, bin/busybox, lib/sysinit-lib.sh,
  board = the board checked, SOURCES and empty mount-point directories), the cmdline rules of a release image
  still apply, and init and the library may not contain a debug shell, a serial login, a network
  listener or a hard-coded key. With --bench it asks a trial image for system mode: /system-mode and
  /lib/sysinit-lib.sh are required, /board names the board, and every other trial rule stays in
  force. A Spot (rook) bench image carries /system-mode only when checked with --system, and its
  system-mode ramdisk carries no FPGA bitstream (lib/techo5-fw).
- With --kernel-of OTHER.img, verifies that the kernel+DTB payload is identical.
"""
import argparse
import hashlib
import importlib.util
import os
import re
import struct
import sys
import zlib

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import pack  # noqa: E402


def _load_check_hardening():
    spec = importlib.util.spec_from_file_location(
        "check_hardening", os.path.join(HERE, "check-hardening.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


check_hardening = _load_check_hardening()

FDT_BEGIN_NODE = 1
FDT_END_NODE = 2
FDT_PROP = 3
FDT_NOP = 4
FDT_END = 9

# Sound in a Show first-boot trial (capture-only microphone test): these must not be built in,
# and these speaker codec / amplifier modules must not be in the ramdisk.
TRIAL_SOUND_NOT_BUILTIN = (
    b"CONFIG_SND_SOC_MT8163", b"CONFIG_SND_SOC_MT8163_AMZN_SHOW", b"CONFIG_SND_SOC_MT8163_AMZN_SPI",
    b"CONFIG_SND_SOC_TLV320AIC3101", b"CONFIG_SND_SOC_MAX98396", b"CONFIG_SND_SOC_TAS5805M",
    b"CONFIG_SND_SOC_RT5616",
)
TRIAL_SOUND_FORBIDDEN_MODULES = ("snd-soc-max98396", "snd-soc-tas5805m", "snd-soc-rt5616", "snd-soc-rl6231")
# Speaker trial (--speaker-trial, cronos bench image, alone (S1, S2) or with --system (S3, where the init sets
# the amplifier to its minimum before it starts the system); NOTES-CRONOS-SPEAKER.md): the
# one exception to the rules above. The MAX98396 module may sit only at this path, outside the modules tree
# modprobe indexes, so only bench/init's explicit insmod loads it; the ramdisk carries the marker the init
# keys the speaker setup on; /sound keeps amzn,dac-codec and still has no amplifier switch line.
SPEAKER_TRIAL_MARKER = "speaker-trial"
SPEAKER_TRIAL_MODULE = "lib/speaker/snd-soc-max98396.ko"
# checkers and crown: bench mode only (never --system). The RT5616's modules, the probe that reads GPIO35 and the codec,
# the check script and its tone, whose bytes are compared with make-tone.py's. /sound keeps the codec and the
# amplifier line, which the sound driver starts high (off).
RT5616_TRIAL_FILES = ("lib/speaker/snd-soc-rl6231.ko", "lib/speaker/snd-soc-rt5616.ko", "lib/speaker/techo5-spk-probe.ko",
                      "lib/speaker/speaker-check", "lib/speaker/speaker-tone.raw", "lib/speaker/speaker-tone.sha256")
SPEAKER_TRIAL_FILES = {
    "cronos": (SPEAKER_TRIAL_MODULE,),
    "checkers": RT5616_TRIAL_FILES,
    "crown": RT5616_TRIAL_FILES,
}

# Boot images must never embed SSH keys or proprietary Wi-Fi/BT firmware or NVRAM.
FORBIDDEN_NAMES = (".ssh", "authorized_keys", "firmware", "brcm", ".hcd", "nvram", ".nvm")
# Bench-only debug tokens prohibited in a default/release boot image cmdline.
BENCH_ONLY_CMDLINE = (
    "rdinit=",
    "earlycon",
    "loglevel=7",
    "init=/bin/sh",
    "watchdog.open_timeout=",
    "mtk_wdt.nowayout=",
    "mt8163_earlyfb",
    "console=tty0",
    "initcall_debug",
    "watchdog_thresh=",
    "cpufreq.off=",
)
# Tokens no image may carry, bench and diagnostic images included (matched as a prefix of a
# cmdline word): the 8250 earlycon does unaligned 32-bit reads on the MT6577 UART
# (reg-shift 2) and faults inside parse_early_param().
NEVER_CMDLINE_PREFIXES = ("earlycon", "keep_bootcon")
EMMC_NODE_SUFFIX = "/" + pack.TRIAL_EMMC_NODE
CPU_ENABLE_METHOD = b"mediatek,mt8163-smp\0"


# The CPU supply (vproc_errors).
VPROC_MIN_UV, VPROC_MAX_UV = 1150000, 1300000
VPROC_VSEL_GPIO = 34
VPROC_PINMUX = struct.pack(">I", VPROC_VSEL_GPIO << 8)  # MT8163_PIN_34_KPROW1__FUNC_GPIO34
# The boards whose trees must also put the pin in GPIO mode: a gpio-hog sets its level and direction only.
VSEL_PIN_STATE_BOARDS = ("checkers", "crown", "rook")

# The speaker amplifier enable of the RT5616 Shows (amp_errors): GPIO 35, low is ON.
AMP_BOARDS = ("checkers", "crown")
AMP_GPIO = 35
AMP_PINMUX = struct.pack(">I", AMP_GPIO << 8)  # MT8163_PIN_35_KPROW2__FUNC_GPIO35


def gunzip_all(data):
    """Decompress one gzip member; return (decompressed, trailing bytes)."""
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    out = d.decompress(data)
    if not d.eof:
        raise ValueError("gzip stream does not end")
    return out, d.unused_data


def extract_ikconfig(vmlinux):
    """Extract embedded IKCONFIG bytes from an uncompressed arm64 Image, or None."""
    at = vmlinux.find(b"IKCFG_ST\x1f\x8b\x08")
    if at < 0:
        return None
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    cfg = d.decompress(vmlinux[at + 8:])
    if not d.eof:
        raise ValueError("truncated IKCONFIG gzip stream")
    if not d.unused_data.startswith(b"IKCFG_ED"):
        raise ValueError("IKCONFIG stream missing IKCFG_ED end marker")
    return cfg


def cpio_entries(cpio):
    """Parse newc cpio into {normalized_name: (mode, data)} with strict bounds checks."""
    entries = {}
    p = 0
    n_len = len(cpio)
    while True:
        if p + 110 > n_len or cpio[p:p + 6] != b"070701":
            raise ValueError("bad or truncated cpio header at %d" % p)
        f = [int(cpio[p + 6 + 8 * i:p + 14 + 8 * i], 16) for i in range(13)]
        mode, filesize, namesize = f[1], f[6], f[11]
        if namesize < 1 or p + 110 + namesize > n_len:
            raise ValueError("invalid cpio namesize %d at %d" % (namesize, p))
        raw_name = cpio[p + 110:p + 110 + namesize]
        if not raw_name.endswith(b"\0") or b"\0" in raw_name[:-1]:
            raise ValueError("malformed cpio entry name NUL termination at %d" % p)
        name = raw_name[:-1].decode("utf-8")
        p += 110 + namesize
        p += -p % 4
        if p + filesize > n_len:
            raise ValueError("truncated cpio entry data for %r at %d" % (name, p))
        data = cpio[p:p + filesize]
        p += filesize
        p += -p % 4
        if p > n_len:
            raise ValueError("truncated cpio padding after %r" % name)
        if name == "TRAILER!!!":
            if filesize != 0:
                raise ValueError("non-zero TRAILER!!! filesize %d" % filesize)
            break
        norm = name
        while norm.startswith("./"):
            norm = norm[2:]
        if norm == ".":
            norm = ""
        if norm.startswith("/") or ".." in norm.split("/"):
            raise ValueError("unsafe cpio entry path %r" % name)
        if norm in entries:
            raise ValueError("duplicate cpio entry %r" % norm)
        entries[norm] = (mode, data)
    if any(cpio[p:]):
        raise ValueError("non-zero trailing data after cpio trailer")
    return entries


def parse_fdt_props(dtb):
    """Walk an FDT v17+ blob with strict bounds checks and return {node_path: {prop_name: bytes}}."""
    if len(dtb) < 40:
        raise ValueError("DTB shorter than 40-byte FDT header")
    (
        magic, totalsize, off_struct, off_strings, off_mem_rsvmap,
        version, _, _, size_strings, size_struct,
    ) = struct.unpack_from(">10I", dtb, 0)
    if magic != pack.FDT_MAGIC:
        raise ValueError("bad FDT magic %#x" % magic)
    if totalsize != len(dtb):
        raise ValueError("FDT totalsize %d != blob length %d" % (totalsize, len(dtb)))
    if version < 17:
        raise ValueError("unsupported FDT version %d (require >= 17)" % version)
    if off_mem_rsvmap < 40 or off_mem_rsvmap > totalsize or (off_mem_rsvmap % 8) != 0:
        raise ValueError("invalid FDT off_mem_rsvmap %#x" % off_mem_rsvmap)
    rpos = off_mem_rsvmap
    while True:
        if rpos + 16 > totalsize:
            raise ValueError("unterminated FDT mem_rsvmap")
        raddr, rsz = struct.unpack_from(">QQ", dtb, rpos)
        rpos += 16
        if raddr == 0 and rsz == 0:
            break
    if off_struct < 40 or (off_struct % 4) != 0 or (size_struct % 4) != 0:
        raise ValueError("unaligned or invalid FDT struct section")
    if off_strings < 40:
        raise ValueError("invalid FDT strings offset %#x" % off_strings)
    if off_struct + size_struct > totalsize or off_strings + size_strings > totalsize:
        raise ValueError("FDT sections extend past totalsize")

    props = {}
    stack = []
    pos = off_struct
    end = off_struct + size_struct
    saw_end = False
    while pos + 4 <= end:
        token, = struct.unpack_from(">I", dtb, pos)
        pos += 4
        if token == FDT_BEGIN_NODE:
            nul = dtb.index(b"\0", pos, end)
            name = dtb[pos:nul].decode("ascii", errors="replace")
            if not stack and name != "":
                raise ValueError("FDT root node must have empty name, got %r" % name)
            pos = (nul + 1 + 3) & ~3
            if pos > end:
                raise ValueError("FDT node name padding exceeds struct section")
            path = "/" if not stack else ("/" + "/".join(stack[1:] + [name]))
            stack.append(name)
            props.setdefault(path, {})
        elif token == FDT_END_NODE:
            if not stack:
                raise ValueError("unmatched FDT_END_NODE")
            stack.pop()
        elif token == FDT_PROP:
            if not stack:
                raise ValueError("FDT_PROP outside of any node")
            if pos + 8 > end:
                raise ValueError("truncated FDT_PROP header")
            plen, nameoff = struct.unpack_from(">2I", dtb, pos)
            pos += 8
            next_pos = (pos + plen + 3) & ~3
            if pos + plen > end or next_pos > end:
                raise ValueError("FDT_PROP value (len %d) exceeds struct section" % plen)
            if nameoff >= size_strings:
                raise ValueError("FDT_PROP nameoff %d >= size_strings %d" % (nameoff, size_strings))
            val = dtb[pos:pos + plen]
            pos = next_pos
            snul = dtb.index(b"\0", off_strings + nameoff, off_strings + size_strings)
            pname = dtb[off_strings + nameoff:snul].decode("ascii", errors="replace")
            cur_path = "/" if len(stack) == 1 else ("/" + "/".join(stack[1:]))
            props.setdefault(cur_path, {})[pname] = val
        elif token == FDT_NOP:
            continue
        elif token == FDT_END:
            saw_end = True
            break
        else:
            raise ValueError("unknown FDT token %d at %#x" % (token, pos - 4))
    if not saw_end:
        raise ValueError("FDT struct section missing FDT_END token")
    if stack:
        raise ValueError("FDT struct section has %d unclosed node(s)" % len(stack))
    return props


def extract_kernel(img):
    if len(img) < pack.PAGE_SIZE or img[:8] != pack.BOOT_MAGIC:
        raise ValueError("not a valid Android boot image")
    ksize, = struct.unpack_from("<I", img, 8)
    page, = struct.unpack_from("<I", img, 36)
    if page != pack.PAGE_SIZE or ksize == 0 or page + ksize > len(img):
        raise ValueError("invalid kernel offset/size in --kernel-of image")
    return img[page:page + ksize]


CRONOS_LK_VERSIONS = (
    b"proto\0",
    b"hvt\0",
    b"evt\0",
    b"dvt\0",
    b"dvt_3_1\0",
    b"dvt_3_2\0",
    b"dvt_3_3\0",
    b"pvt\0",
    b"pvt_4_1\0",
    b"pvt_4_2\0",
    b"pvt_4_3\0",
)

CROWN_LK_VERSIONS = (
    b"proto\0",
    b"evt\0",
    b"evt_1_1\0",
    b"dvt\0",
    b"pvt\0",
)

CHECKERS_LK_VERSIONS = (
    b"proto\0",
    b"hvt\0",
    b"evt\0",
    b"dvt\0",
    b"pvt\0",
)

ROOK_LK_VERSIONS = (b"hvt\0", b"evt\0", b"dvt\0", b"pvt\0", b"proto\0")
SHOW_BOARD_SPECS = {
    "cronos": (CRONOS_LK_VERSIONS, b"amazon,cronos"),
    "crown": (CROWN_LK_VERSIONS, b"amazon,crown"),
    "checkers": (CHECKERS_LK_VERSIONS, b"amazon,checkers"),
}


# --system release ramdisk: the only entries it may hold (cronos, checkers, crown, rook).
SYSTEM_RELEASE_ENTRIES = (
    "", "init", "board", "SOURCES", "bin", "bin/busybox", "lib", "lib/sysinit-lib.sh",
    "dev", "proc", "sys", "run", "tmp", "store", "data", "newroot",
)
# What the release init and its library may not contain (checked on code lines, comments stripped):
# no debug shell, serial login, network listener, remote access or key.
SYSTEM_FORBIDDEN_CODE = (
    "ttyGS", "ttyS", "getty", "telnetd", "dropbear", "sshd", "nc -l", "netcat", "setsid",
    "sh -i", "sh -l", "/dev/console", "authorized_keys", "ssh-", "BEGIN ", "init=/bin/sh",
    "usb_gadget", "configfs",
)


def node_available(fdt, path):
    """Whether the kernel sees the node: neither it nor any parent has a status other than okay."""
    parts = [p for p in path.split("/") if p]
    for n in range(len(parts) + 1):
        st = fdt.get("/" + "/".join(parts[:n]), {}).get("status")
        if st is not None and st.split(b"\0")[0] not in (b"okay", b"ok"):
            return False
    return True


def gpio_hogs(fdt, pin):
    """Every gpio-hog node that names the pin, available or not: [(path, props)]."""
    hogs = []
    for path, props in fdt.items():
        cells = props.get("gpios", b"")
        if "gpio-hog" in props and pin in [struct.unpack_from(">I", cells, at)[0] for at in range(0, len(cells) - 7, 8)]:
            hogs.append((path, props))
    return hogs


def hog_holds_high(fdt, pin):
    """Whether the kernel drives the pin high from a hog: exactly one hog names it, available, directly
    under the pin controller (gpiolib reads no other), active high, output-high and nothing that wins over
    it (gpiolib-of reads input, then output-low, before output-high)."""
    hogs = gpio_hogs(fdt, pin)
    if len(hogs) != 1:
        return False
    path, props = hogs[0]
    parent = fdt.get(path.rsplit("/", 1)[0] or "/", {})
    return (node_available(fdt, path) and "gpio-controller" in parent
            and b"mediatek,mt8163-pinctrl" in parent.get("compatible", b"").split(b"\0")
            and props["gpios"] == struct.pack(">II", pin, 0)
            and "output-high" in props and "output-low" not in props and "input" not in props)


def pin_controllers(fdt):
    return [p for p, v in fdt.items() if b"mediatek,mt8163-pinctrl" in v.get("compatible", b"").split(b"\0")]


def pin_state_uses(fdt, pio, pin):
    """(consumer, property, pin group) for every available node whose pin state names the pin."""
    states = {v["phandle"]: p for p, v in fdt.items() if p.rsplit("/", 1)[0] == pio and "phandle" in v}
    uses = []
    for path, props in fdt.items():
        if not node_available(fdt, path):
            continue
        for name, value in props.items():
            if not re.fullmatch(r"pinctrl-[0-9]+", name):
                continue
            for at in range(0, len(value) - 3, 4):
                state = states.get(value[at:at + 4])
                for sub, sprops in fdt.items():
                    mux = sprops.get("pinmux", b"")
                    if state is not None and sub.startswith(state + "/") and pin in [
                            struct.unpack_from(">I", mux, m)[0] >> 8 for m in range(0, len(mux) - 3, 4)]:
                        uses.append((path, name, sub))
    return uses


def pin_held_high(fdt, pio, uses, pinmux, is_consumer):
    """Whether uses is one default state of a device is_consumer accepts (never the pin controller itself:
    pinctrl-mtk-common would set the level through a gpio_chip it has not made yet) that puts the pin, and
    nothing else, in GPIO mode, output high."""
    if len(uses) != 1:
        return False
    consumer, name, sub = uses[0]
    cprops, sprops = fdt[consumer], fdt[sub]
    return (consumer != pio and name == "pinctrl-0" and cprops.get("pinctrl-names") == b"default\0"
            and is_consumer(cprops) and sprops["pinmux"] == pinmux
            and "output-high" in sprops and "output-low" not in sprops and "input-enable" not in sprops)


def uses_text(uses):
    return ", ".join("%s %s -> %s" % u for u in uses) or "no pin state"


def vproc_errors(idx, fdt, board=None):
    """The CPU supply as Amazon's 4.9 runs it on every MT8163 Echo: the SYM827's VSEL pin (GPIO 34) held
    high, so VSEL1 is the run register (fcs,suspend-voltage-selector 0 leaves VSEL0 for sleep), and a
    range of 1.15 to 1.30 V, Amazon's own operating points. With the selector the other way round the
    kernel writes the register the chip is not using, and the CPU changes speed at a voltage nobody set.

    On MT8163 the hog leaves the pin in whatever function the bootloader chose (the pin range is added
    after hogs run), so for VSEL_PIN_STATE_BOARDS a default pin state on the SYM827's own node, applied
    before its driver probes, must put it in GPIO mode, output high. Any tree that has such a state at
    all is held to the same form."""
    errs = []
    u32 = lambda props, name: (struct.unpack(">I", props[name])[0] if len(props.get(name, b"")) == 4 else None)
    regs = [(p, v) for p, v in fdt.items() if b"silergy,sym827" in v.get("compatible", b"").split(b"\0")]
    if len(regs) != 1:
        return ["DTB[%d] has %d SYM827 CPU supply nodes, expected 1" % (idx, len(regs))]
    path, props = regs[0]
    if u32(props, "fcs,suspend-voltage-selector") != 0:
        errs.append("DTB[%d] %s fcs,suspend-voltage-selector is not 0 (VSEL1 must be the run register)" % (idx, path))
    lo, hi = u32(props, "regulator-min-microvolt"), u32(props, "regulator-max-microvolt")
    if (lo, hi) != (VPROC_MIN_UV, VPROC_MAX_UV):
        errs.append("DTB[%d] %s range is %s to %s uV, must be %d to %d" % (idx, path, lo, hi, VPROC_MIN_UV, VPROC_MAX_UV))
    if not node_available(fdt, path):
        errs.append("DTB[%d] %s (the SYM827) or a parent of it is disabled" % (idx, path))
    if not hog_holds_high(fdt, VPROC_VSEL_GPIO):
        errs.append("DTB[%d] GPIO %d (SYM827 VSEL) is not hogged high" % (idx, VPROC_VSEL_GPIO))
    pios = pin_controllers(fdt)
    if len(pios) != 1:
        errs.append("DTB[%d] %d pin controllers, expected 1" % (idx, len(pios)))
    else:
        uses = pin_state_uses(fdt, pios[0], VPROC_VSEL_GPIO)
        if (uses or board in VSEL_PIN_STATE_BOARDS) and not (
                pin_held_high(fdt, pios[0], uses, VPROC_PINMUX, lambda c: c is props)):
            errs.append("DTB[%d] GPIO %d (SYM827 VSEL) is not put in GPIO mode, output high, by one pin state "
                        "on %s: %s" % (idx, VPROC_VSEL_GPIO, path, uses_text(uses)))
    handle = props.get("phandle")
    for cpu, cprops in fdt.items():
        if cpu.startswith("/cpus/cpu@") and (handle is None or cprops.get("proc-supply") != handle):
            errs.append("DTB[%d] %s proc-supply is not the SYM827" % (idx, cpu))
    return errs


def amp_errors(idx, fdt, hold):
    """The speaker amplifier on GPIO 35 is ON when the line is low, so a tree must never leave it to chance.
    Every tree muxes the pin to GPIO, output high, from a device of its own that probes before the sound
    driver. With hold (a trial tree, whose /sound has no extamp-gpios) a gpio-hog also keeps the line high;
    without it (release and speaker trial) the sound driver must get the line, so no hog may be active."""
    errs = []

    def err(msg):
        errs.append("DTB[%d] GPIO 35 (speaker amplifier, low is on): %s" % (idx, msg))

    snd = fdt.get("/sound", {})
    if "amzn,active-low-extamp-switch" not in snd:
        err("/sound has no amzn,active-low-extamp-switch")
    pios = pin_controllers(fdt)
    if len(pios) != 1:
        err("%d pin controllers, expected 1" % len(pios))
        return errs
    pio = pios[0]
    uses = pin_state_uses(fdt, pio, AMP_GPIO)
    if not pin_held_high(fdt, pio, uses, AMP_PINMUX, lambda c: c.get("compatible") == b"regulator-fixed\0"):
        err("not held high by one pin state of its own (GPIO mode, output-high, on a regulator-fixed node): %s"
            % uses_text(uses))
    if hold:
        if not hog_holds_high(fdt, AMP_GPIO):
            err("not hogged high in a trial tree")
    else:
        if any(node_available(fdt, p) for p, _ in gpio_hogs(fdt, AMP_GPIO)):
            err("a hog is active: only a trial tree may have it (the sound driver needs the line)")
        if snd.get("extamp-gpios") != fdt[pio].get("phandle", b"") + struct.pack(">II", AMP_GPIO, 0):
            err("/sound does not give the line to the driver, active high (extamp-gpios)")
    return errs


# What the RT5616's node must say, and what it must not, as Amazon's 4.9 sets the line-out up on each Show:
# checkers is wired differentially (hw_mode 1; without the property it is single-ended and up to 6 dB hotter than
# 4.9), crown is single-ended and has the codec's GPIO1 high while the line-out plays (amp_control 1).
LINEOUT_PROPS = {
    "checkers": ("amzn,differential-lineout", "amzn,lineout-amp-gpio1"),
    "crown": ("amzn,lineout-amp-gpio1", "amzn,differential-lineout"),
}


def lineout_errors(idx, fdt, board="checkers"):
    """The RT5616's node has its board's line-out property and not the other board's (LINEOUT_PROPS)."""
    has, has_not = LINEOUT_PROPS[board]
    nodes = [(p, v) for p, v in fdt.items() if b"realtek,rt5616" in v.get("compatible", b"").split(b"\0")]
    if len(nodes) != 1:
        return ["DTB[%d] speaker line-out: %d RT5616 codec nodes, expected 1" % (idx, len(nodes))]
    path, props = nodes[0]
    errs = []
    if has not in props:
        errs.append("DTB[%d] speaker line-out: %s has no %s" % (idx, path, has))
    if has_not in props:
        errs.append("DTB[%d] speaker line-out: %s has %s, which is not for %s" % (idx, path, has_not, board))
    return errs


def speaker_tone_errors(ents):
    """The checkers and crown speaker trial plays exactly make-tone.py's tone, by the hash its script checks."""
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "bench", "speaker", "make-tone.py")
    spec = importlib.util.spec_from_file_location("speaker_make_tone", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    tone = mod.tone()
    errs = []
    if ents.get("lib/speaker/speaker-tone.raw", (0, b""))[1] != tone:
        errs.append("speaker trial: speaker-tone.raw is not make-tone.py's tone")
    want_sum = ("%s  speaker-tone.raw\n" % hashlib.sha256(tone).hexdigest()).encode()
    if ents.get("lib/speaker/speaker-tone.sha256", (0, b""))[1] != want_sum:
        errs.append("speaker trial: speaker-tone.sha256 is not the tone's hash")
    return errs


def system_code_errors(name, text):
    """Debug-access findings in an init script (comments and blank lines ignored)."""
    errs = []
    for no, ln in enumerate(text.splitlines(), 1):
        code = ln.split("#", 1)[0] if not ln.lstrip().startswith("#!") else ""
        for bad in SYSTEM_FORBIDDEN_CODE:
            if bad in code:
                errs.append("%s line %d: release init may not contain %r: %s" % (name, no, bad, ln.strip()[:80]))
    return errs


def check(img, bench=False, kernel_of=None, baseline=None, board=None, cpufreq_trial=False, cpufreq_full=False, system=False,
          speaker_trial=False):
    errors = []

    def want(cond, msg):
        if not cond:
            errors.append(msg)

    want(not speaker_trial or (bench and board in SPEAKER_TRIAL_FILES),
         "--speaker-trial is for a cronos, checkers or crown bench image only")
    want(not (speaker_trial and system and board != "cronos"), "the %s speaker trial has no system mode" % board)

    if len(img) < pack.PAGE_SIZE:
        return ["shorter than one page"]

    hdr = struct.unpack_from("<8s10I16s512s32s1024s", img, 0)
    (
        magic, ksize, kaddr, rsize, raddr, ssize, saddr, tags,
        page, hv, osv, name, cmd, digest, extra,
    ) = hdr

    want(magic == pack.BOOT_MAGIC, "magic %r" % (magic,))
    want(ksize > 0, "empty kernel")
    want(kaddr == pack.KERNEL_ADDR, "kernel_addr %#x" % kaddr)
    want(rsize > 0, "empty ramdisk")
    want(raddr == pack.RAMDISK_ADDR, "ramdisk_addr %#x" % raddr)
    want(ssize == 0, "second_size %d" % ssize)
    want(saddr == pack.SECOND_ADDR, "second_addr %#x" % saddr)
    want(tags == pack.TAGS_ADDR, "tags_addr %#x" % tags)
    want(page == pack.PAGE_SIZE, "page_size %d" % page)
    want(hv == pack.HEADER_VERSION, "header_version %d" % hv)
    want(osv == pack.OS_VERSION, "os_version %#x" % osv)
    want(name == pack.BOARD_NAME.ljust(16, b"\0"), "board name %r" % (name,))
    want(extra == pack.EXTRA_CMDLINE.encode().ljust(1024, b"\0"), "extra_cmdline not empty")
    want(not any(img[pack.HEADER_SIZE:pack.PAGE_SIZE]), "header page padding is not zero")

    cmd_raw, sep, cmd_tail = cmd.partition(b"\0")
    want(bool(sep) and not any(cmd_tail), "cmdline field is not NUL-terminated with zero padding")
    cmd_str = cmd_raw.decode("ascii", errors="replace")
    # Known before the kernel is opened only when --board is given; the baseline's board is
    # used further down otherwise (and the two must agree there).
    show_trial_early = bench and board in SHOW_BOARD_SPECS
    cmd_base = pack.TRIAL_CMDLINE if show_trial_early else pack.CMDLINE
    want(
        cmd_str == cmd_base or cmd_str.startswith(cmd_base + " "),
        "cmdline does not start with %r: %r" % (cmd_base, cmd_str),
    )
    want(
        len(cmd_raw) <= pack.lk_header_cmdline_max(board or "rook"),
        "header cmdline is %d characters; stock %s LK is only known to take %d"
        % (len(cmd_raw), board or "rook", pack.lk_header_cmdline_max(board or "rook")),
    )
    cmd_words = cmd_str.split()
    kv_last = {}
    for w in cmd_words:
        if "=" in w:
            k, v = w.split("=", 1)
            kv_last[k] = v

    for w in cmd_words:
        for bad_p in NEVER_CMDLINE_PREFIXES:
            want(not w.startswith(bad_p), "cmdline token %r is not allowed in any image" % w)
    if "mt8163_earlyfb" in cmd_words or "mt8163_earlyfb" in kv_last:
        want(
            kv_last.get("console") != "tty0" and "console=tty0" not in cmd_words,
            "console=tty0 next to mt8163_earlyfb shuts the screen console out",
        )

    # Hardening-weakening tokens prohibited in EVERY boot image (release and bench):
    for bad_w in ("mitigations=off", "nokpti", "nospectre_v2"):
        want(bad_w not in cmd_words, "forbidden weakening cmdline token %r" % bad_w)
    if "kpti" in kv_last:
        want(kv_last["kpti"] not in ("0", "off"), "forbidden kpti=%s" % kv_last["kpti"])
    if "randomize_kstack_offset" in kv_last:
        want(
            kv_last["randomize_kstack_offset"] not in ("0", "off"),
            "forbidden randomize_kstack_offset=%s" % kv_last["randomize_kstack_offset"],
        )
    if "kfence.sample_interval" in kv_last:
        want(kv_last["kfence.sample_interval"] != "0", "forbidden kfence.sample_interval=0")
    if "sysctl.kernel.kptr_restrict" in kv_last:
        want(
            kv_last["sysctl.kernel.kptr_restrict"] == "2",
            "sysctl.kernel.kptr_restrict must be 2, got %r" % kv_last["sysctl.kernel.kptr_restrict"],
        )
    if "sysctl.kernel.dmesg_restrict" in kv_last:
        want(
            kv_last["sysctl.kernel.dmesg_restrict"] == "1",
            "sysctl.kernel.dmesg_restrict must be 1, got %r" % kv_last["sysctl.kernel.dmesg_restrict"],
        )
    if "panic" in kv_last:
        try:
            want(int(kv_last["panic"]) > 0, "panic timeout must be > 0, got %r" % kv_last["panic"])
        except ValueError:
            errors.append("invalid panic=%r" % kv_last["panic"])

    if bench:
        want(kv_last.get("rdinit") == "/init", "bench cmdline missing effective rdinit=/init")
        if show_trial_early:
            # The Show bootloader's command line budget is too small for these words; the
            # trial kernels carry them as CONFIG_WATCHDOG_OPEN_TIMEOUT=90 and
            # CONFIG_WATCHDOG_NOWAYOUT=y (checked in IKCONFIG below). A word on the command
            # line may still not weaken them.
            want(
                kv_last.get("watchdog.open_timeout", "90") == "90",
                "Show trial cmdline overrides watchdog.open_timeout",
            )
            want(
                kv_last.get("mtk_wdt.nowayout", "1") == "1",
                "Show trial cmdline overrides mtk_wdt.nowayout",
            )
            want("panic" in kv_last, "Show trial cmdline has no panic= (TRIAL_CMDLINE carries none)")
        else:
            want(
                kv_last.get("watchdog.open_timeout") == "90",
                "bench cmdline missing effective watchdog.open_timeout=90",
            )
            want(
                kv_last.get("mtk_wdt.nowayout") == "1",
                "bench cmdline missing effective mtk_wdt.nowayout=1",
            )
    else:
        want(cmd_str == pack.CMDLINE, "release cmdline carries unexpected extra flags: %r" % cmd_str)
        for bad_tok in BENCH_ONLY_CMDLINE:
            want(
                bad_tok not in cmd_str,
                "release cmdline must not carry bench/debug token %r" % bad_tok,
            )
        for bad_rel in ("debug", "ignore_loglevel"):
            want(bad_rel not in cmd_words, "release cmdline must not carry %r" % bad_rel)
        for bad_k in ("rdinit", "init"):
            want(bad_k not in kv_last, "release cmdline must not carry %s=" % bad_k)
        if "loglevel" in kv_last:
            try:
                want(int(kv_last["loglevel"]) < 7, "release loglevel>=7 forbidden")
            except ValueError:
                errors.append("invalid loglevel=%r" % kv_last["loglevel"])

    k_at = pack.PAGE_SIZE
    r_at = k_at + pack.pad(ksize)
    end = r_at + pack.pad(rsize)
    kernel = img[k_at:k_at + ksize]
    ramdisk = img[r_at:r_at + rsize]
    want(len(img) == end, "image size %d, expected %d" % (len(img), end))
    want(len(kernel) == ksize and len(ramdisk) == rsize, "image ends early")
    want(not any(img[k_at + ksize:r_at]), "padding after kernel is not zero")
    want(not any(img[r_at + rsize:]), "padding after ramdisk is not zero")
    want(
        digest == pack.image_id(kernel, ramdisk).ljust(32, b"\0"),
        "SHA-1 id does not match contents",
    )
    want(len(img) <= pack.BOOT_PARTITION_SIZE, "image exceeds 16 MiB partition (%d bytes)" % len(img))

    if kernel_of is not None:
        try:
            want(kernel == extract_kernel(kernel_of), "kernel+DTB differs from --kernel-of image")
        except (ValueError, struct.error) as e:
            errors.append("--kernel-of: %s" % e)

    # Decompress Image.gz, validate arm64 Image header + IKCONFIG hardening, and validate DTB
    try:
        vmlinux, dtb = gunzip_all(kernel)
    except (zlib.error, ValueError) as e:
        return errors + ["Image.gz: %s" % e]

    try:
        eff_ksize = pack.arm64_effective_image_size(vmlinux)
        want(
            kaddr + eff_ksize <= pack.BL31_ADDR,
            "arm64 Image footprint (%d bytes) collides with BL31 at %#x"
            % (eff_ksize, pack.BL31_ADDR),
        )
    except (ValueError, struct.error) as e:
        errors.append("kernel: %s" % e)

    bdata = None
    ikcfg = None
    try:
        ikcfg = extract_ikconfig(vmlinux)
        want(bench or b"\nCONFIG_TECHO5_PIN_REPORT=y\n" not in (ikcfg or b""),
             "release kernel carries the trial pin report (CONFIG_TECHO5_PIN_REPORT)")
        if ikcfg is None:
            errors.append("kernel Image is missing embedded IKCONFIG (CONFIG_IKCONFIG=y required)")
        else:
            if baseline is None:
                bdata = check_hardening.load_baseline()
            elif isinstance(baseline, str):
                bdata = check_hardening.load_baseline(baseline)
            else:
                bdata = baseline
            herrs, _, _ = check_hardening.evaluate(ikcfg, bdata)
            errors.extend(herrs)
    except (zlib.error, ValueError) as e:
        errors.append("IKCONFIG: %s" % e)

    eff_board = board
    if eff_board is None and isinstance(bdata, dict):
        eff_board = bdata.get("board")
    if eff_board is None:
        eff_board = "rook"
    show_trial = bench and eff_board in SHOW_BOARD_SPECS
    trial_sound = False
    want(not system or eff_board in ("cronos", "checkers", "crown", "rook"),
         "--system is for a cronos, checkers, crown or rook image (board: %s)" % eff_board)
    # Show boards, release and trial alike: the MT7668 Bluetooth driver is a module that the
    # init (trial) or the rootfs (release) loads after Wi-Fi has its firmware running. Built
    # in, it sets the chip up first and stalls Wi-Fi TX (cronos trial 6).
    if eff_board in SHOW_BOARD_SPECS and ikcfg is not None:
        for sym in (b"CONFIG_BT_MTKSDIO", b"CONFIG_BT_MTK"):
            want(
                b"\n" + sym + b"=y\n" not in b"\n" + ikcfg + b"\n",
                "Show kernel has %s=y (must be a module: Bluetooth loads after Wi-Fi)" % sym.decode("ascii"),
            )
    want(
        show_trial == show_trial_early,
        "a Show first-boot trial image must be checked with --board (%s)" % eff_board,
    )
    want(
        len(cmd_raw) <= pack.lk_header_cmdline_max(eff_board),
        "header cmdline is %d characters; stock %s LK is only known to take %d"
        % (len(cmd_raw), eff_board, pack.lk_header_cmdline_max(eff_board)),
    )
    if show_trial:
        if ikcfg is not None:
            for line in (b"CONFIG_WATCHDOG_NOWAYOUT=y", b"CONFIG_WATCHDOG_OPEN_TIMEOUT=90"):
                want(
                    b"\n" + line + b"\n" in b"\n" + ikcfg + b"\n",
                    "Show first-boot trial kernel lacks %s" % line.decode("ascii"),
                )
        if cpufreq_trial:
            # Explicit cpufreq trial (build.sh CPUFREQ_TRIAL=1, --cpufreq-trial): the governor runs,
            # inside the trial-DT OPP cap that check_trial_cpu_opp enforces on every DTB.
            want(
                "cpufreq.off" not in kv_last,
                "Show cpufreq trial cmdline must not carry cpufreq.off",
            )
        else:
            want(
                kv_last.get("cpufreq.off") == "1",
                "Show first-boot trial cmdline missing effective cpufreq.off=1",
            )
        # A Show trial must never be able to drive the speaker amplifier. Either sound is compiled
        # out, or (capture-only microphone trial) every one of these holds: no sound hardware
        # driver built in (all modules, loaded after the restore), no speaker codec module in the
        # ramdisk, and no speaker codec or amplifier line in any DTB's /sound node.
        if ikcfg is not None and b"\nCONFIG_SND=" in b"\n" + ikcfg:
            trial_sound = True
            for sym in TRIAL_SOUND_NOT_BUILTIN:
                want(
                    b"\n" + sym + b"=y\n" not in b"\n" + ikcfg + b"\n",
                    "Show first-boot trial kernel has sound and %s=y (must be a module or off)"
                    % sym.decode("ascii"),
                )

    # Spot bench images: cpufreq.off=1 unless built as a cpufreq trial (build.sh CPUFREQ_TRIAL=1, which
    # passes --cpufreq-trial), and then none; its DTBs are the release ones (check_rook_cpu_opp).
    rook_bench = bench and eff_board == "rook"
    if rook_bench:
        if cpufreq_trial:
            want("cpufreq.off" not in kv_last, "Spot cpufreq trial cmdline must not carry cpufreq.off")
        else:
            want(kv_last.get("cpufreq.off") == "1", "Spot bench cmdline missing effective cpufreq.off=1")

    def check_rook_cpu_opp(idx, fdt):
        """A Spot cpufreq trial runs the release table: nothing above Amazon's 1.3 GHz, which it must
        reach, no OPP asking Vproc for more than 1.30 V, and Amazon's voltage at 1.216 and 1.3 GHz."""
        if not (rook_bench and cpufreq_trial):
            return
        prefix = "/" + pack.TRIAL_CPU_OPP_TABLE + "/"
        nodes = {p: v for p, v in fdt.items() if p.startswith(prefix)}
        want(bool(nodes), "DTB[%d] Spot cpufreq trial has no %s OPP nodes" % (idx, pack.TRIAL_CPU_OPP_TABLE))
        top = 0
        for path, props in nodes.items():
            if props.get("status", b"okay\0").split(b"\0")[0] not in (b"okay", b"ok"):
                continue
            hz, uv = props.get("opp-hz", b""), props.get("opp-microvolt", b"")
            want(len(hz) == 8 and len(uv) >= 4, "DTB[%d] CPU OPP %s lacks opp-hz or opp-microvolt" % (idx, path))
            if len(hz) != 8 or len(uv) < 4:
                continue
            rate, volts = struct.unpack(">Q", hz)[0], struct.unpack(">I", uv[:4])[0]
            top = max(top, rate)
            want(rate <= pack.TRIAL_CPU_FULL_HZ, "DTB[%d] CPU OPP %s is above 1.3 GHz" % (idx, path))
            want(volts <= 1300000, "DTB[%d] CPU OPP %s asks for %d uV, above 1.30 V" % (idx, path, volts))
            if rate in pack.TRIAL_CPU_FULL_VOLTS:
                want(volts == pack.TRIAL_CPU_FULL_VOLTS[rate],
                     "DTB[%d] CPU OPP %s is %d uV, Amazon runs it at %d" % (idx, path, volts, pack.TRIAL_CPU_FULL_VOLTS[rate]))
        want(top == pack.TRIAL_CPU_FULL_HZ, "DTB[%d] Spot cpufreq trial tops out at %d Hz, not 1.3 GHz" % (idx, top))

    def check_common_fdt(idx, fdt):
        """Checks every MT8163 DTB must pass, whatever the board."""
        errors.extend(vproc_errors(idx, fdt, eff_board))
        if eff_board in LINEOUT_PROPS:
            errors.extend(lineout_errors(idx, fdt, eff_board))
        for path, props in fdt.items():
            if path.startswith("/cpus/cpu@"):
                want(
                    props.get("enable-method") == CPU_ENABLE_METHOD,
                    "DTB[%d] %s enable-method is %r, MT8163 needs mediatek,mt8163-smp"
                    % (idx, path, props.get("enable-method")),
                )

    def check_trial_sound(idx, fdt):
        """A trial DTB never names a speaker codec or the amplifier line in /sound (a speaker trial keeps
        the codec and only that)."""
        if not show_trial:
            return
        snd = fdt.get("/sound", {})
        if speaker_trial:
            want("amzn,dac-codec" in snd, "DTB[%d] speaker trial /sound has no amzn,dac-codec" % idx)
            for bad_prop in pack.TRIAL_SPEAKER_DROP.get(eff_board, pack.TRIAL_SPEAKER_DROP_PROPS):
                want(bad_prop not in snd, "DTB[%d] speaker trial /sound node still has %s" % (idx, bad_prop))
            return
        for bad_prop in pack.TRIAL_SOUND_DROP_PROPS:
            want(bad_prop not in snd, "DTB[%d] trial /sound node still has %s" % (idx, bad_prop))

    def check_trial_cpu_opp(idx, fdt):
        """A trial DTB has no usable CPU OPP above 1.133 GHz (the built-in governor starts at probe); a
        --cpufreq-full trial none above Amazon's own top rate, 1.3 GHz, and it must reach that rate."""
        if not show_trial:
            return
        cap = pack.TRIAL_CPU_FULL_HZ if cpufreq_full else pack.TRIAL_CPU_MAX_HZ
        top = 0
        prefix = "/" + pack.TRIAL_CPU_OPP_TABLE + "/"
        nodes = {p: v for p, v in fdt.items() if p.startswith(prefix)}
        want(bool(nodes), "DTB[%d] trial has no %s OPP nodes" % (idx, pack.TRIAL_CPU_OPP_TABLE))
        usable = 0
        for path, props in nodes.items():
            st = props.get("status", b"okay\0").split(b"\0")[0]
            if st not in (b"okay", b"ok"):
                continue
            hz = props.get("opp-hz", b"")
            want(len(hz) == 8, "DTB[%d] trial CPU OPP %s has no 64-bit opp-hz" % (idx, path))
            if len(hz) == 8:
                usable += 1
                top = max(top, struct.unpack(">Q", hz)[0])
                want(
                    struct.unpack(">Q", hz)[0] <= cap,
                    "DTB[%d] trial CPU OPP %s is usable above %d Hz" % (idx, path, cap),
                )
        want(usable > 0 or not nodes, "DTB[%d] trial has no usable CPU OPP" % idx)
        if cpufreq_full:
            want(top == pack.TRIAL_CPU_FULL_HZ, "DTB[%d] full cpufreq trial tops out at %d Hz, not 1.3 GHz" % (idx, top))
            # Amazon's own pairs (mt_cpufreq.c opp_tbl_e1_1) for the rates only this trial reaches, and no
            # OPP asking Vproc for more than its 1.30 V top.
            for path, props in nodes.items():
                hz, uv = props.get("opp-hz", b""), props.get("opp-microvolt", b"")
                if len(uv) < 4:
                    continue
                volts = struct.unpack(">I", uv[:4])[0]
                want(volts <= 1300000, "DTB[%d] CPU OPP %s asks for %d uV, above 1.30 V" % (idx, path, volts))
                if len(hz) == 8 and struct.unpack(">Q", hz)[0] in pack.TRIAL_CPU_FULL_VOLTS:
                    need = pack.TRIAL_CPU_FULL_VOLTS[struct.unpack(">Q", hz)[0]]
                    want(volts == need, "DTB[%d] CPU OPP %s is %d uV, Amazon runs it at %d" % (idx, path, volts, need))

    def check_show_emmc(idx, fdt):
        emmc_paths = [p for p in fdt if p.endswith(EMMC_NODE_SUFFIX)]
        want(len(emmc_paths) == 1, "DTB[%d] has %d eMMC host nodes" % (idx, len(emmc_paths)))
        if len(emmc_paths) != 1:
            return
        want(
            fdt.get("/aliases", {}).get("mmc0") == emmc_paths[0].encode("ascii") + b"\0",
            "DTB[%d] /aliases/mmc0 does not name %s (eMMC must be mmcblk0)" % (idx, emmc_paths[0]),
        )
        if not show_trial:
            return
        emmc = fdt[emmc_paths[0]]
        for bad_prop in pack.TRIAL_EMMC_DROP_PROPS:
            want(
                bad_prop not in emmc,
                "DTB[%d] trial eMMC node still has %s" % (idx, bad_prop),
            )
        mf = emmc.get("max-frequency", b"")
        want(
            len(mf) == 4 and struct.unpack(">I", mf)[0] <= pack.TRIAL_EMMC_MAX_HZ,
            "DTB[%d] trial eMMC max-frequency %r exceeds %d Hz" % (idx, mf, pack.TRIAL_EMMC_MAX_HZ),
        )
        for sp in [p for p in fdt if p.endswith("/" + pack.TRIAL_SDIO_NODE)]:
            sdio = fdt[sp]
            for bad_prop in pack.TRIAL_SDIO_DROP_PROPS:
                want(bad_prop not in sdio, "DTB[%d] trial SDIO node still has %s" % (idx, bad_prop))
            sf = sdio.get("max-frequency", b"")
            want(
                len(sf) == 4 and struct.unpack(">I", sf)[0] <= pack.TRIAL_SDIO_MAX_HZ,
                "DTB[%d] trial SDIO max-frequency %r exceeds %d Hz" % (idx, sf, pack.TRIAL_SDIO_MAX_HZ),
            )

    try:
        dtb_blobs = pack.split_fdt_blobs(dtb)
        if eff_board == "rook" or eff_board in SHOW_BOARD_SPECS:
            if eff_board == "rook":
                want_vers, want_compat = ROOK_LK_VERSIONS, b"amazon,rook"
            else:
                want_vers, want_compat = SHOW_BOARD_SPECS[eff_board]
            want(
                len(dtb_blobs) == len(want_vers),
                "%s requires %d appended DTBs for stock LK revisions, found %d"
                % (eff_board, len(want_vers), len(dtb_blobs)),
            )
            seen_vers = []
            for idx, blob in enumerate(dtb_blobs):
                fdt = parse_fdt_props(blob)
                check_common_fdt(idx, fdt)
                if eff_board == "rook":
                    want(fdt.get("/memory", {}).get("device_type") == b"memory\0",
                         "DTB[%d] missing exact /memory node for stock rook LK" % idx)
                    check_rook_cpu_opp(idx, fdt)
                else:
                    check_show_emmc(idx, fdt)
                    check_trial_sound(idx, fdt)
                    check_trial_cpu_opp(idx, fdt)
                    if eff_board in AMP_BOARDS or "amzn,active-low-extamp-switch" in fdt.get("/sound", {}):
                        errors.extend(amp_errors(idx, fdt, hold=show_trial and not speaker_trial))
                root_props = fdt.get("/", {})
                compat = [s for s in root_props.get("compatible", b"").split(b"\0") if s]
                want(
                    want_compat in compat,
                    "DTB[%d] /compatible missing %s: %r"
                    % (idx, want_compat.decode("ascii"), compat),
                )
                ver = root_props.get("version")
                seen_vers.append(ver)
                chosen = fdt.get("/chosen", {})
                want("bootargs" in chosen, "DTB[%d] /chosen/bootargs missing" % idx)
                if eff_board in SHOW_BOARD_SPECS:
                    # Stock LK edits /memory by exact node name, and the stock BL31 answers PSCI
                    # CPU_ON on the SMC32 id (Amazon's 4.9 device trees use it on every Show).
                    want("/memory" in fdt, "DTB[%d] has no /memory node (stock LK edits it by name)" % idx)
                    psci = fdt.get("/psci", {})
                    want(
                        psci.get("cpu_on") == struct.pack(">I", 0x84000003),
                        "DTB[%d] /psci cpu_on is %r, stock BL31 needs 0x84000003" % (idx, psci.get("cpu_on")),
                    )
            missing_vers = [
                v.rstrip(b"\0").decode("ascii")
                for v in want_vers
                if v not in seen_vers
            ]
            want(
                not missing_vers,
                "%s appended DTBs missing stock LK /version revision(s): %s"
                % (eff_board, ", ".join(missing_vers)),
            )
            want(
                len(set(seen_vers)) == len(seen_vers),
                "%s appended DTBs contain duplicate /version entries: %r" % (eff_board, seen_vers),
            )
        else:
            errors.append(
                "unsupported board %r (expected 'rook', 'cronos', 'crown', or 'checkers')" % (eff_board,)
            )
    except (ValueError, struct.error) as e:
        errors.append("DTB: %s" % e)

    # Check ramdisk bounds and contents
    want(
        not (raddr < pack.BL31_ADDR + pack.BL31_SIZE and raddr + rsize > pack.KERNEL_ADDR),
        "ramdisk (%d bytes at %#x) overlaps kernel/BL31" % (rsize, raddr),
    )
    want(
        not (raddr < pack.RAMOOPS_ADDR + pack.RAMOOPS_SIZE and raddr + rsize > pack.RAMOOPS_ADDR),
        "ramdisk (%d bytes at %#x) overlaps ramoops" % (rsize, raddr),
    )
    try:
        cpio, rest = gunzip_all(ramdisk)
        want(not rest, "trailing bytes after ramdisk gzip stream")
        ents = cpio_entries(cpio)
        # The speaker trial marker only ever travels with --speaker-trial, and never with system mode.
        want(speaker_trial or SPEAKER_TRIAL_MARKER not in ents,
             "ramdisk carries /%s but the image is not checked as a speaker trial" % SPEAKER_TRIAL_MARKER)
        want(not (SPEAKER_TRIAL_MARKER in ents and "system-mode" in ents) or (speaker_trial and system),
             "ramdisk carries both /%s and /system-mode but is not checked with --speaker-trial --system"
             % SPEAKER_TRIAL_MARKER)
        if speaker_trial:
            want(SPEAKER_TRIAL_MARKER in ents, "speaker trial ramdisk missing /%s" % SPEAKER_TRIAL_MARKER)
            for sname in SPEAKER_TRIAL_FILES.get(board, ()):
                want(sname in ents, "speaker trial ramdisk missing /%s" % sname)
            if board in ("checkers", "crown"):
                errors.extend(speaker_tone_errors(ents))
        for ename in ents:
            if trial_sound:
                base = ename.rsplit("/", 1)[-1]
                for bad in TRIAL_SOUND_FORBIDDEN_MODULES:
                    allowed = speaker_trial and ename in SPEAKER_TRIAL_FILES.get(board, ())
                    want(allowed or not base.startswith(bad), "trial ramdisk carries a speaker codec module: %s" % ename)
            low = ename.lower()
            for bad in FORBIDDEN_NAMES:
                want(bad not in low, "forbidden file in ramdisk (%s): %s" % (bad, ename))
        if bench:
            want("init" in ents, "bench ramdisk missing /init")
            if "init" in ents:
                imode = ents["init"][0]
                want((imode & 0o170000) == 0o100000, "bench /init is not a regular file")
                want((imode & 0o111) != 0, "bench /init is not executable")
            want("bin/busybox" in ents, "bench ramdisk missing /bin/busybox")
            if "bin/busybox" in ents:
                want(ents["bin/busybox"][1][:4] == b"\x7fELF", "bench /bin/busybox is not ELF")
            want("SOURCES" in ents, "bench ramdisk missing /SOURCES GPL notice")
            if system:
                want("system-mode" in ents, "system-mode trial ramdisk missing /system-mode")
                want("lib/sysinit-lib.sh" in ents, "system-mode trial ramdisk missing /lib/sysinit-lib.sh")
                want("board" in ents and ents["board"][1].strip() == eff_board.encode(),
                     "system-mode trial ramdisk /board is not %s" % eff_board)
            if eff_board == "rook":
                # The Spot: system mode only when checked as such, and then without the bench bitstream
                # (the system uses the unit's own verified copy from /data, sysinit-lib.sh).
                want(system or "system-mode" not in ents,
                     "Spot bench ramdisk carries /system-mode but is not checked with --system")
                if system:
                    want(not any(k == "lib/techo5-fw" or k.startswith("lib/techo5-fw/") for k in ents),
                         "Spot system-mode ramdisk carries the bench FPGA bitstream (lib/techo5-fw)")
        elif system:
            unknown = sorted(k for k in ents if k not in SYSTEM_RELEASE_ENTRIES)
            want(not unknown, "release system ramdisk has unexpected entries: %s" % ", ".join(unknown[:5]))
            for need in ("init", "bin/busybox", "lib/sysinit-lib.sh", "board", "SOURCES"):
                want(need in ents, "release system ramdisk missing /%s" % need)
            if "init" in ents:
                imode = ents["init"][0]
                want((imode & 0o170000) == 0o100000 and (imode & 0o111) != 0, "release /init is not an executable regular file")
                want(ents["init"][1].startswith(b"#!/bin/busybox sh"), "release /init does not start with #!/bin/busybox sh")
                errors.extend(system_code_errors("init", ents["init"][1].decode("utf-8", errors="replace")))
            if "lib/sysinit-lib.sh" in ents:
                errors.extend(system_code_errors("lib/sysinit-lib.sh", ents["lib/sysinit-lib.sh"][1].decode("utf-8", errors="replace")))
            if "bin/busybox" in ents:
                want(ents["bin/busybox"][1][:4] == b"\x7fELF", "release /bin/busybox is not ELF")
            want("board" not in ents or ents["board"][1].strip() == eff_board.encode(),
                 "release /board is not %s" % eff_board)
            for dname in ("bin", "lib", "dev", "proc", "sys", "run", "tmp", "store", "data", "newroot"):
                if dname in ents:
                    want((ents[dname][0] & 0o170000) == 0o040000, "release /%s is not a directory" % dname)
        else:
            extra_ents = sorted(k for k in ents if k != "")
            want(
                not extra_ents,
                "default release ramdisk must be empty except root directory (found: %s)"
                % ", ".join(extra_ents[:5]),
            )
            if "" in ents:
                want(
                    (ents[""][0] & 0o170000) == 0o040000,
                    "default release ramdisk root entry is not a directory",
                )
    except (zlib.error, ValueError, UnicodeDecodeError) as e:
        errors.append("ramdisk: %s" % e)

    return errors


def main(argv):
    ap = argparse.ArgumentParser(description="Validate an MT8163 (rook, cronos, crown, or checkers) boot image.")
    ap.add_argument("--bench", action="store_true", help="validate as bench image (requires /init, busybox)")
    ap.add_argument(
        "--board",
        choices=("rook", "cronos", "crown", "checkers"),
        default=None,
        help="target MT8163 board",
    )
    ap.add_argument("--system", action="store_true",
                    help="cronos, checkers, crown or rook: release image with the release init; with --bench: a trial with system mode")
    ap.add_argument("--speaker-trial", action="store_true",
                    help="cronos or checkers bench image of the speaker trial (codec modules in /lib/speaker, /sound keeps the codec)")
    ap.add_argument("--baseline", default=None, help="hardening baseline JSON path")
    ap.add_argument("--kernel-of", default=None, help="require identical kernel+DTB to this image")
    ap.add_argument(
        "--cpufreq-trial",
        action="store_true",
        help="bench trial with cpufreq running (no cpufreq.off=1); on the Show boards the trial-DT OPP cap "
        "still applies, on the Spot the release table must top out at 1.3 GHz and 1.30 V",
    )
    ap.add_argument(
        "--cpufreq-full",
        action="store_true",
        help="cronos, checkers or crown cpufreq trial with Amazon's whole OPP table (pack.py --trial-cpu-full): up to 1.3 GHz, no higher",
    )
    ap.add_argument("image", help="boot image to check")
    args = ap.parse_args(argv[1:])

    with open(args.image, "rb") as f:
        img = f.read()
    other = None
    if args.kernel_of:
        with open(args.kernel_of, "rb") as f:
            other = f.read()

    if args.cpufreq_trial and not args.bench:
        ap.error("--cpufreq-trial needs --bench")
    if args.cpufreq_full and not (args.cpufreq_trial and args.board in ("cronos", "checkers", "crown")):
        ap.error("--cpufreq-full needs --cpufreq-trial and --board cronos, checkers or crown")
    errors = check(img, bench=args.bench, kernel_of=other, baseline=args.baseline, board=args.board,
                   cpufreq_trial=args.cpufreq_trial, cpufreq_full=args.cpufreq_full, system=args.system, speaker_trial=args.speaker_trial)
    for e in errors:
        print("FAIL:", e)
    if errors:
        return 1
    rsize, = struct.unpack_from("<I", img, 16)
    mode = "bench" if args.bench else "default"
    print("OK: %s (%s), %d bytes, header v%d, ramdisk %d bytes" % (
        args.image, mode, len(img), pack.HEADER_VERSION, rsize
    ))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Pack an MT8163 (Echo Spot "rook") Android boot image (header v0).

    pack.py [--cmdline-append EXTRA] [--ramdisk-addr ADDR] [--board BOARD] [--trial-dt]
            [--trial-cmdline] Image.gz DTB ramdisk.cpio.gz OUT.img

The header is built from the constants stock Amazon LK and kaeru expect on rook:
header version 0, 2048-byte pages, Image.gz with appended DTB at 0x40080000,
ramdisk at 0x44000000, tags at 0x48000000, no second stage.

Also checks rook's physical memory constraints before writing:
- Uncompressed arm64 Image (including .bss from the arm64 Image header image_size
  at offset 16) must end below stock BL31 (0x43000000).
- Ramdisk must fit in 32-bit physical space without overlapping kernel/BL31
  (0x40080000..0x43030000) or ram_console/ramoops (0x44400000..0x44500000).
- Total boot image must fit inside the 16 MiB boot / recovery partition.

--trial-dt (first-boot trial images of the Echo Show boards only) caps the eMMC host in
every appended DTB at high speed, 52 MHz: the HS200/HS400 mode properties are blanked
with FDT_NOP words and max-frequency is lowered in place, so each blob keeps its size and
layout. The SDIO host (mmc@11250000) gets the same treatment: UHS modes blanked, 50 MHz.
The release DTB is never touched.

--trial-cmdline (the same images) starts the header command line from TRIAL_CMDLINE, the
release one without its panic and RCU-stall words, so that the trial's own words fit under
what the Show bootloader takes (LK_HEADER_CMDLINE_MAX_SHOW); bench/init sets the sysctl.

--board (default rook) picks the bootloader's limit for the header command line.
"""
import argparse
import hashlib
import struct
import sys
import zlib

BOOT_MAGIC = b"ANDROID!"
KERNEL_ADDR = 0x40080000   # Stock rook LK kernel load address
RAMDISK_ADDR = 0x44000000  # Stock rook LK ramdisk load address
SECOND_ADDR = 0x40F78000   # Stock rook LK value; unused (no second stage)
TAGS_ADDR = 0x48000000     # Stock rook LK tags / DTB address
PAGE_SIZE = 2048
HEADER_VERSION = 0
OS_VERSION = 0
BOARD_NAME = b""
HEADER_SIZE = 1632         # Android boot image header v0 size (before padding to PAGE_SIZE)

BL31_ADDR = 0x43000000     # Stock BL31 (tee1) reserved base
BL31_SIZE = 0x00030000     # Stock BL31 (tee1) reserved size
RAMOOPS_ADDR = 0x44400000  # LK ram_console (0x44400000) + ramoops (0x44410000..0x444f0000)
RAMOOPS_SIZE = 0x00100000  # 1 MiB reserved crash/console window (0x44400000..0x44500000)
BOOT_PARTITION_SIZE = 16 * 1024 * 1024  # rook boot and recovery partitions are 16 MiB each

FDT_MAGIC = 0xD00DFEED

# First-boot trial device tree (--trial-dt): eMMC host node name, the tuning modes removed
# from it, and the clock cap left in place (MMC high speed, no tuning, no HS200).
TRIAL_EMMC_NODE = "mmc@11230000"
TRIAL_EMMC_MAX_HZ = 52000000
TRIAL_EMMC_DROP_PROPS = (
    "mmc-hs200-1_8v",
    "mmc-hs200-1_2v",
    "mmc-hs400-1_8v",
    "mmc-hs400-1_2v",
    "mmc-hs400-enhanced-strobe",
)

# The SDIO host (MT7668 Wi-Fi/BT): same in-place cap with the UHS modes removed, so the card
# stays at high speed (50 MHz, no tuning) instead of SDR104, where 6.18's first CMD53 read fails
# with a data CRC error.
TRIAL_SDIO_NODE = "mmc@11250000"
TRIAL_SDIO_MAX_HZ = 50000000
TRIAL_SDIO_DROP_PROPS = (
    "sd-uhs-sdr12",
    "sd-uhs-sdr25",
    "sd-uhs-sdr50",
    "sd-uhs-sdr104",
    "sd-uhs-ddr50",
)
# The Show sound node in every trial image: no speaker codec and no amplifier switch line, so the
# machine driver registers a capture-only card (patch 0067) and nothing in a trial can configure
# or enable the speaker amplifier.
TRIAL_SOUND_NODE = "sound"
TRIAL_SOUND_DROP_PROPS = ("amzn,dac-codec", "extamp-gpios")
# Speaker trial (--trial-speaker, cronos only; NOTES-CRONOS-SPEAKER.md S1): /sound keeps amzn,dac-codec so
# the card gets its playback link, and still loses the amplifier switch line, which on the RT5616 boards
# enables the external amplifier and is absent from the MAX98396 board's DT anyway.
TRIAL_SPEAKER_DROP_PROPS = ("extamp-gpios",)
# checkers and crown (RT5616): the sound driver itself must hold the line (it starts it high, off), so nothing is dropped
# and the hog stays off. Their speaker trial is bench mode only.
TRIAL_SPEAKER_DROP = {"cronos": TRIAL_SPEAKER_DROP_PROPS, "checkers": (), "crown": ()}
# checkers and crown: the speaker amplifier enable (GPIO 35) is ON when low, so taking extamp-gpios away is not
# enough. Their trees carry a disabled gpio-hog that drives it high, and --trial-dt enables it by removing its
# status. Not for a speaker trial, where the sound driver needs the line.
TRIAL_AMP_HOG = "extamp-off-hog"

# A first-boot trial runs the CPUs no faster than 1.133 GHz at 1.20 V (the lowest 1.20 V OPP in Amazon's
# table), even when cpufreq.off=1 is dropped and the built-in governor starts at probe: every CPU OPP
# above this rate is marked unavailable (status = "fail"), which the OPP core skips (drivers/opp/of.c
# walks for_each_available_child_of_node), so cpufreq never sees it. "turbo-mode" would not do: cpufreq
# only hides turbo OPPs from the table, schedutil can still be handed the boost range.
# Not lower: on every frequency change mediatek-cpufreq parks the CPUs on MAINPLL (1092 MHz) while the
# ARM PLL retunes, at the voltage of the lowest OPP at or above 1092 MHz, and fails probe with
# "failed to get intermediate opp" (-ERANGE) without one (cronos cpufreq trial 1, 2026-12-12, at a
# 1.05 GHz cap). Amazon's 4.9 mt_cpufreq.c does the same: Vproc to its FREQ2 voltage (1.20 V) before
# switching to MAINPLL. So the CPUs pass through 1092 MHz at 1.20 V whatever the cap is.
TRIAL_CPU_OPP_TABLE = "opp-table-cpu"
TRIAL_CPU_MAX_HZ = 1133000000
# --trial-cpu-full (the Shows only, build.sh CPUFREQ_FULL=1): the trial keeps Amazon's whole table, 1.216 and
# 1.3 GHz included (Vproc 1.25-1.30 V on the SYM827 VSEL1 run register, as Amazon's 4.9 runs every day),
# for the one trial that measures them under load. Nothing above Amazon's own top rate is ever allowed.
TRIAL_CPU_FULL_HZ = 1300000000
# Amazon's voltage for each rate only the full trial reaches (check-boot.py --cpufreq-full checks them).
TRIAL_CPU_FULL_VOLTS = {1216000000: 1250000, 1300000000: 1300000}

TRIAL_NODES = {
    TRIAL_EMMC_NODE: (TRIAL_EMMC_DROP_PROPS, TRIAL_EMMC_MAX_HZ),
    TRIAL_SDIO_NODE: (TRIAL_SDIO_DROP_PROPS, TRIAL_SDIO_MAX_HZ),
}

# Stock LK builds the kernel command line with unbounded sprintf() calls: its own words, the
# header command line, then more of its own. A header command line that is too long makes LK
# hang before the kernel starts, with its last picture on the screen until the watchdog resets.
#
# rook (LK 20220824_171625): a 768-byte .data buffer with the display driver table behind
# it. Try 5 of the Spot (341 characters) hung there; 268 is the longest that has booted.
LK_HEADER_CMDLINE_MAX = 268
# cronos (LK 44072a3-20240709_162755, read from a unit's lk partition): a 1024-byte .data
# buffer at 0x4bd581a4, and boot_linux_fdt copies the finished string into a 1024-byte stack
# buffer behind an 8-byte tag header, with a "BUFFEND" guard after it ("ERROR: fdt buff
# overflow" and a hang when the guard is hit). LK's own words on a unit are 548 characters in
# front of the header command line and 274 behind it (lcm=, fps=, vram=, veritymode, bl_level,
# printk.disable_uart, bootprof, boot_reason, serialno, bootreason, nt35521_id), so the
# string fits while the header command line is at most 1015 - 822 = 193 characters, less
# whatever the unit's own words grow by. 150 is the longest that is known to boot (the
# 4.9 image the units run every day), and that is the rule. crown's LK (20240709_164449)
# has the same 1024-byte buffer; its own words and the checkers LK were not measured, so
# the same rule holds there until someone does.
LK_HEADER_CMDLINE_MAX_SHOW = 150
SHOW_BOARDS = ("cronos", "crown", "checkers")


def lk_header_cmdline_max(board="rook"):
    """Longest header command line the board's stock LK is known to take."""
    return LK_HEADER_CMDLINE_MAX_SHOW if board in SHOW_BOARDS else LK_HEADER_CMDLINE_MAX


# bootopt= first (stock LK inspects it). *_ignore_unused keep clocks, power domains,
# and PMIC rails enabled during Stage A1 bring-up. cpuidle.off=1 prevents PSCI CPU_SUSPEND
# calls against stock BL31. panic=5 and panic_on_rcu_stall=1 ensure a wedged boot
# reboots instead of hanging. Bench-only debug flags (loglevel=7, rdinit=/init,
# watchdog.open_timeout=90, mtk_wdt.nowayout=1) are never placed in this default CMDLINE,
# and earlycon is in no image at all (check-boot.py): the 8250 earlycon faults on the
# MT6577 UART (reg-shift 2) and took the Spot's second try down.
# No console= here: stock LK already passes console=tty0 console=ttyS0,921600n1 (and on rook
# console=ttyMT0,921600n1) in front of the header command line.
TRIAL_CMDLINE = (
    "bootopt=64S3,32N2,64N2 "
    "clk_ignore_unused pd_ignore_unused regulator_ignore_unused "
    "cpuidle.off=1"
)
CMDLINE = TRIAL_CMDLINE + " panic=5 sysctl.kernel.panic_on_rcu_stall=1"
EXTRA_CMDLINE = ""


def pad(n):
    return (n + PAGE_SIZE - 1) // PAGE_SIZE * PAGE_SIZE


def image_id(kernel, ramdisk=b"", second=b""):
    """Android boot header v0 SHA-1 id over kernel, ramdisk, and second stage."""
    h = hashlib.sha1()
    for blob in (kernel, ramdisk, second):
        h.update(blob)
        h.update(struct.pack("<I", len(blob)))
    return h.digest()


def arm64_effective_image_size(vmlinux):
    """Return effective in-memory footprint of an arm64 Image (max of file len and header image_size)."""
    if len(vmlinux) < 64 or vmlinux[56:60] != b"ARM\x64":
        raise ValueError("decompressed Image.gz is not an arm64 Image")
    hdr_image_size, = struct.unpack_from("<Q", vmlinux, 16)
    if hdr_image_size == 0:
        raise ValueError("arm64 Image header image_size is 0")
    return max(len(vmlinux), hdr_image_size)


def header(
    kernel_size, ramdisk_size, digest, cmdline=CMDLINE, ramdisk_addr=RAMDISK_ADDR, board="rook"
):
    if "\0" in cmdline or "\0" in EXTRA_CMDLINE:
        raise ValueError("cmdline must not contain NUL bytes")
    cmd_bytes = cmdline.encode("ascii")
    extra_bytes = EXTRA_CMDLINE.encode("ascii")
    if len(cmd_bytes) >= 512:
        raise ValueError("cmdline too long (%d >= 512)" % len(cmd_bytes))
    if len(cmd_bytes) > lk_header_cmdline_max(board):
        raise ValueError(
            "cmdline is %d characters; stock %s LK is only known to take %d"
            % (len(cmd_bytes), board, lk_header_cmdline_max(board))
        )
    if len(extra_bytes) >= 1024:
        raise ValueError("extra_cmdline too long (%d >= 1024)" % len(extra_bytes))
    if not (0 <= ramdisk_addr <= 0xFFFFFFFF):
        raise ValueError("ramdisk_addr %#x out of 32-bit header range" % ramdisk_addr)
    hdr = struct.pack(
        "<8s10I16s512s32s1024s",
        BOOT_MAGIC,
        kernel_size, KERNEL_ADDR,
        ramdisk_size, ramdisk_addr,
        0, SECOND_ADDR,
        TAGS_ADDR, PAGE_SIZE, HEADER_VERSION, OS_VERSION,
        BOARD_NAME,
        cmd_bytes,
        digest.ljust(32, b"\0"),
        extra_bytes,
    )
    assert len(hdr) == HEADER_SIZE, len(hdr)
    return hdr.ljust(PAGE_SIZE, b"\0")


def split_fdt_blobs(dtb):
    """Split one or more back-to-back Flattened Device Tree (FDT) blobs with strict bounds checks."""
    if len(dtb) < 40:
        raise ValueError("DTB payload is shorter than 40-byte FDT header")
    blobs = []
    pos = 0
    total = len(dtb)
    while pos < total:
        if pos + 40 > total:
            raise ValueError("trailing truncated FDT header (%d bytes) at offset %d" % (total - pos, pos))
        magic, fdt_size = struct.unpack_from(">2I", dtb, pos)
        if magic != FDT_MAGIC:
            raise ValueError("DTB at offset %d does not start with FDT magic (%#x)" % (pos, magic))
        if fdt_size < 40 or pos + fdt_size > total:
            raise ValueError(
                "DTB at offset %d has invalid totalsize %d (remaining %d)" % (pos, fdt_size, total - pos)
            )
        blobs.append(dtb[pos:pos + fdt_size])
        pos += fdt_size
    if not blobs:
        raise ValueError("empty DTB payload")
    return blobs


def trial_fdt(blob, speaker=False, cpu_max_hz=TRIAL_CPU_MAX_HZ, speaker_drop=TRIAL_SPEAKER_DROP_PROPS):
    """Return one FDT blob with its eMMC host capped at 52 MHz, its SDIO host at 50 MHz without UHS, and
    its top-level sound node without a speaker codec or amplifier line, the amplifier hog of checkers and crown
    enabled, and every CPU OPP above 1.133 GHz marked unavailable (same size)."""
    (
        magic, totalsize, off_struct, off_strings, _, version, _, _, size_strings, size_struct,
    ) = struct.unpack_from(">10I", blob, 0)
    if magic != FDT_MAGIC or totalsize != len(blob) or version < 17:
        raise ValueError("--trial-dt: not a v17+ FDT blob")
    if off_struct + size_struct > totalsize or off_strings + size_strings > totalsize:
        raise ValueError("--trial-dt: FDT sections extend past totalsize")
    out = bytearray(blob)
    nop = struct.pack(">I", 4)
    stack = []
    pos = off_struct
    end = off_struct + size_struct
    capped = set()
    opp_table_seen = False
    status_off = blob.find(b"\0status\0", off_strings, off_strings + size_strings)
    status_off = status_off + 1 - off_strings if status_off >= 0 else None
    while pos + 4 <= end:
        token, = struct.unpack_from(">I", blob, pos)
        tpos = pos
        pos += 4
        if token == 1:  # FDT_BEGIN_NODE
            nul = blob.index(b"\0", pos, end)
            stack.append(blob[pos:nul].decode("ascii", errors="replace"))
            pos = (nul + 1 + 3) & ~3
        elif token == 2:  # FDT_END_NODE
            if not stack:
                raise ValueError("--trial-dt: unmatched FDT_END_NODE")
            stack.pop()
        elif token == 3:  # FDT_PROP
            if pos + 8 > end:
                raise ValueError("--trial-dt: truncated FDT_PROP")
            plen, nameoff = struct.unpack_from(">2I", blob, pos)
            vpos = pos + 8
            pos = (vpos + plen + 3) & ~3
            if pos > end or nameoff >= size_strings:
                raise ValueError("--trial-dt: FDT_PROP outside the struct or strings section")
            snul = blob.index(b"\0", off_strings + nameoff, off_strings + size_strings)
            pname = blob[off_strings + nameoff:snul].decode("ascii", errors="replace")
            cfg = TRIAL_NODES.get(stack[-1]) if stack else None
            if len(stack) >= 2 and stack[-2] == TRIAL_CPU_OPP_TABLE and pname == "opp-hz":
                opp_table_seen = True
                if plen != 8:
                    raise ValueError("--trial-dt: %s opp-hz is not one 64-bit cell" % stack[-1])
                hz, = struct.unpack_from(">Q", blob, vpos)
                if hz > cpu_max_hz:
                    if status_off is None:
                        raise ValueError("--trial-dt: no \"status\" string in the DTB to disable %s" % stack[-1])
                    # The 8-byte opp-hz becomes an 8-byte status = "fail" (same size, node unavailable).
                    struct.pack_into(">I", out, tpos + 8, status_off)
                    out[vpos:vpos + 8] = b"fail\0\0\0\0"
            elif stack and stack[-1] == TRIAL_AMP_HOG and pname == "status" and not speaker:
                out[tpos:pos] = nop * ((pos - tpos) // 4)
            elif stack and stack[-1] == TRIAL_SOUND_NODE and len(stack) == 2 and pname in (speaker_drop if speaker else TRIAL_SOUND_DROP_PROPS):
                out[tpos:pos] = nop * ((pos - tpos) // 4)
            elif cfg:
                drop, max_hz = cfg
                if pname in drop:
                    out[tpos:pos] = nop * ((pos - tpos) // 4)
                elif pname == "max-frequency":
                    if plen != 4:
                        raise ValueError("--trial-dt: %s max-frequency is not one cell" % stack[-1])
                    hz, = struct.unpack_from(">I", blob, vpos)
                    struct.pack_into(">I", out, vpos, min(hz, max_hz))
                    capped.add(stack[-1])
        elif token == 4:  # FDT_NOP
            continue
        elif token == 9:  # FDT_END
            break
        else:
            raise ValueError("--trial-dt: unknown FDT token %d" % token)
    if not opp_table_seen:
        raise ValueError("--trial-dt: no %s with opp-hz nodes to cap" % TRIAL_CPU_OPP_TABLE)
    for node in TRIAL_NODES:
        if node not in capped:
            raise ValueError("--trial-dt: no %s node with a max-frequency property to cap" % node)
    return bytes(out)


def trial_dtb(dtb, speaker=False, cpu_max_hz=TRIAL_CPU_MAX_HZ, speaker_drop=TRIAL_SPEAKER_DROP_PROPS):
    """Apply trial_fdt() to every appended FDT blob."""
    if cpu_max_hz not in (TRIAL_CPU_MAX_HZ, TRIAL_CPU_FULL_HZ):
        raise ValueError("--trial-dt: CPU cap %d is neither the trial cap nor Amazon's top rate" % cpu_max_hz)
    return b"".join(trial_fdt(b, speaker=speaker, cpu_max_hz=cpu_max_hz, speaker_drop=speaker_drop) for b in split_fdt_blobs(dtb))


def validate_inputs(image_gz, dtb, ramdisk, ramdisk_addr=RAMDISK_ADDR):
    if not (0 <= ramdisk_addr <= 0xFFFFFFFF) or ramdisk_addr + len(ramdisk) > 0x100000000:
        raise ValueError("ramdisk (%d bytes at %#x) exceeds 32-bit physical address space" % (
            len(ramdisk), ramdisk_addr
        ))
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    vmlinux = d.decompress(image_gz)
    if not d.eof or d.unused_data:
        raise ValueError("Image.gz is not a single complete gzip stream")
    eff_ksize = arm64_effective_image_size(vmlinux)
    if KERNEL_ADDR + eff_ksize > BL31_ADDR:
        raise ValueError(
            "arm64 Image footprint (%d bytes at %#x) collides with BL31 at %#x"
            % (eff_ksize, KERNEL_ADDR, BL31_ADDR)
        )
    split_fdt_blobs(dtb)

    rd_end = ramdisk_addr + len(ramdisk)
    if ramdisk_addr < BL31_ADDR + BL31_SIZE and rd_end > KERNEL_ADDR:
        raise ValueError(
            "ramdisk (%d bytes at %#x) overlaps kernel/BL31 (%#x..%#x)"
            % (len(ramdisk), ramdisk_addr, KERNEL_ADDR, BL31_ADDR + BL31_SIZE)
        )
    if ramdisk_addr < RAMOOPS_ADDR + RAMOOPS_SIZE and rd_end > RAMOOPS_ADDR:
        raise ValueError(
            "ramdisk (%d bytes at %#x) overlaps ramoops (%#x..%#x)"
            % (len(ramdisk), ramdisk_addr, RAMOOPS_ADDR, RAMOOPS_ADDR + RAMOOPS_SIZE)
        )


def pack(
    image_gz, dtb, ramdisk, cmdline=CMDLINE, ramdisk_addr=RAMDISK_ADDR, trial_dt=False,
    board="rook", trial_speaker=False, trial_cpu_full=False,
):
    if trial_speaker and (not trial_dt or board not in TRIAL_SPEAKER_DROP):
        raise ValueError("--trial-speaker is for a cronos, checkers or crown --trial-dt image only")
    validate_inputs(image_gz, dtb, ramdisk, ramdisk_addr=ramdisk_addr)
    if trial_cpu_full and (not trial_dt or board not in ("cronos", "checkers", "crown")):
        raise ValueError("--trial-cpu-full is for a cronos, checkers or crown --trial-dt image only")
    if trial_dt:
        dtb = trial_dtb(dtb, speaker=trial_speaker, speaker_drop=TRIAL_SPEAKER_DROP.get(board, TRIAL_SPEAKER_DROP_PROPS),
                        cpu_max_hz=TRIAL_CPU_FULL_HZ if trial_cpu_full else TRIAL_CPU_MAX_HZ)
    kernel = image_gz + dtb
    img = (
        header(
            len(kernel),
            len(ramdisk),
            image_id(kernel, ramdisk),
            cmdline=cmdline,
            ramdisk_addr=ramdisk_addr,
            board=board,
        )
        + kernel.ljust(pad(len(kernel)), b"\0")
        + ramdisk.ljust(pad(len(ramdisk)), b"\0")
    )
    if len(img) > BOOT_PARTITION_SIZE:
        raise ValueError(
            "boot image %d bytes exceeds %d-byte partition" % (len(img), BOOT_PARTITION_SIZE)
        )
    return img


def main(argv):
    ap = argparse.ArgumentParser(description="Pack an MT8163 rook Android boot image (v0).")
    ap.add_argument("--cmdline-append", default="", help="extra tokens appended to CMDLINE")
    ap.add_argument(
        "--ramdisk-addr",
        type=lambda v: int(v, 0),
        default=RAMDISK_ADDR,
        help="override ramdisk load address (default %#x)" % RAMDISK_ADDR,
    )
    ap.add_argument(
        "--trial-dt",
        action="store_true",
        help="first-boot trial image: cap the eMMC host at 52 MHz high speed in every DTB",
    )
    ap.add_argument(
        "--trial-speaker",
        action="store_true",
        help="cronos, checkers or crown speaker trial (with --trial-dt): keep /sound amzn,dac-codec; cronos drops extamp-gpios, "
        "checkers keeps it and its amplifier hog off",
    )
    ap.add_argument(
        "--trial-cpu-full",
        action="store_true",
        help="cronos or checkers cpufreq trial (with --trial-dt): keep Amazon's whole CPU OPP table, up to 1.3 GHz",
    )
    ap.add_argument(
        "--trial-cmdline",
        action="store_true",
        help="first-boot trial image: start from TRIAL_CMDLINE (no panic=, no RCU-stall sysctl)",
    )
    ap.add_argument(
        "--board",
        choices=("rook",) + SHOW_BOARDS,
        default="rook",
        help="board whose bootloader limit applies to the header command line (default rook)",
    )
    ap.add_argument("image_gz", help="compressed arm64 kernel (Image.gz)")
    ap.add_argument("dtb", help="concatenated revision DTBs (rook: hvt, evt, dvt, pvt, proto)")
    ap.add_argument("ramdisk", help="gzip-compressed newc cpio initramfs")
    ap.add_argument("out", help="output Android boot image path")
    args = ap.parse_args(argv[1:])

    if "\0" in args.cmdline_append:
        print("FAIL: --cmdline-append must not contain NUL bytes", file=sys.stderr)
        return 1
    base = TRIAL_CMDLINE if args.trial_cmdline else CMDLINE
    cmdline = base if not args.cmdline_append else (base + " " + args.cmdline_append.strip())
    with open(args.image_gz, "rb") as f:
        image_gz = f.read()
    with open(args.dtb, "rb") as f:
        dtb = f.read()
    with open(args.ramdisk, "rb") as f:
        ramdisk = f.read()

    try:
        img = pack(
            image_gz, dtb, ramdisk, cmdline=cmdline, ramdisk_addr=args.ramdisk_addr,
            trial_dt=args.trial_dt, board=args.board, trial_speaker=args.trial_speaker,
            trial_cpu_full=args.trial_cpu_full,
        )
    except (ValueError, struct.error, zlib.error, UnicodeEncodeError) as e:
        print("FAIL:", e, file=sys.stderr)
        return 1

    with open(args.out, "wb") as f:
        f.write(img)
    print(
        "kernel+dtb %d, ramdisk %d, boot image %d of %d, header cmdline %d of %d"
        % (
            len(image_gz) + len(dtb),
            len(ramdisk),
            len(img),
            BOOT_PARTITION_SIZE,
            len(cmdline),
            lk_header_cmdline_max(args.board),
        )
    )
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Compare daily eMMC flash writes between today's TECHO5 kernel and a new mainline kernel
on the same physical unit (docs/mainline-plan.md Rule 8 and docs/security.md).

Acceptance criteria:
  1. Both runs are measured on the same physical unit over at least --min-hours (default 24 h)
     without a mid-soak reboot resetting /sys/block/<mmc>/stat.
  2. Trim accounting matches echod/internal/hardware/metrics/flash.go:
       - Kernels < 4.18 (< 15 fields in /sys/block/<mmc>/stat) merge BLKDISCARD into field 7
         (sectors written), so scheduled fstrim bytes recorded in /run/techo5/flash-trimmed
         are subtracted.
       - Mainline 6.18 (>= 15 fields in /sys/block/<mmc>/stat) separates actual writes (field 7)
         from discards (field 14). Any discard sectors outside a recorded scheduled fstrim
         fail the check as an unintended continuous `discard` mount or background trim.
  3. Candidate daily writes (MiB/day) must not exceed today's kernel on the same unit by more
     than --max-increase-pct (default 10.0%).

Input formats accepted for --baseline and --candidate (or --baseline-start/--baseline-end and
--candidate-start/--candidate-end):
  - Two-snapshot text files captured with `--print-capture-cmd` (start snapshot concatenated
    with end snapshot, or passed as separate *-start / *-end files).
  - JSON object with either {"start": {...}, "end": {...}} or pre-aggregated soak fields
    {"unit": "...", "kernel": "...", "elapsed_seconds": ..., "bytes_written": ...}.
"""
import argparse
import json
import math
import os
import sys

STAT_FIELDS_WITH_DISCARDS = 15
SECTOR_BYTES = 512
MIB = float(1024 * 1024)
DAY_SECONDS = 86400.0

CAPTURE_CMD = (
    "sh -c '"
    "dev=\"\"; "
    "for d in /sys/block/mmcblk*; do "
    "  b=${d##*/}; "
    "  case ${b#mmcblk} in \"\"|*[!0-9]*) continue;; esac; "
    "  [ \"$(cat \"$d/device/type\" 2>/dev/null)\" = MMC ] && { dev=$b; break; }; "
    "done; "
    "uid_raw=$(cat \"/sys/block/$dev/device/cid\" /proc/device-tree/serial-number /proc/idme/serial 2>/dev/null | tr -d \"\\000\\r\\n \"); "
    "unit=\"\"; "
    "[ -n \"$uid_raw\" ] && unit=id-$(printf \"%s\" \"$uid_raw\" | sha256sum | cut -c1-16); "
    "printf \"=== techo5-emmc-snapshot ===\\n\"; "
    "printf \"unit=%s\\n\" \"$unit\"; "
    "printf \"kernel=%s\\n\" \"$(cat /proc/sys/kernel/osrelease 2>/dev/null)\"; "
    "printf \"boot_id=%s\\n\" \"$(cat /proc/sys/kernel/random/boot_id 2>/dev/null)\"; "
    "printf \"uptime_s=%s\\n\" \"$(awk \"{print \\$1}\" /proc/uptime 2>/dev/null)\"; "
    "printf \"mmc_dev=%s\\n\" \"$dev\"; "
    "printf \"mmc_stat=%s\\n\" \"$(cat \"/sys/block/$dev/stat\" 2>/dev/null | tr -s \" \")\"; "
    "printf \"flash_trimmed=%s\\n\" \"$(cat /run/techo5/flash-trimmed 2>/dev/null)\""
    "'"
)


def _parse_kv_blocks(text):
    """Parse one or two `key=value` snapshot blocks separated by `=== ... ===` headers or blank lines."""
    blocks = []
    cur = {}
    for raw in text.splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("==="):
            if cur:
                blocks.append(cur)
                cur = {}
            continue
        if "=" in line:
            k, v = line.split("=", 1)
            k = k.strip()
            v = v.strip()
            if k in cur and k in ("uptime_s", "mmc_stat"):
                blocks.append(cur)
                cur = {}
            cur[k] = v
    if cur:
        blocks.append(cur)
    return blocks


def _finite_float(val, name, *, min_val=None):
    f = float(val)
    if not math.isfinite(f):
        raise ValueError("%s must be finite, got %r" % (name, val))
    if min_val is not None and f < min_val:
        raise ValueError("%s must be >= %s, got %r" % (name, min_val, val))
    return f


def _parse_snapshot_dict(d):
    """Normalize one snapshot dict into {unit, kernel, boot_id, uptime_s, stat_fields, trimmed_bytes}."""
    out = {
        "unit": str(d.get("unit", "")).strip(),
        "kernel": str(d.get("kernel", "")).strip(),
        "boot_id": str(d.get("boot_id", "")).strip(),
        "mmc_dev": str(d.get("mmc_dev", "mmcblk0")).strip() or "mmcblk0",
    }
    if "uptime_s" not in d:
        raise ValueError("snapshot missing uptime_s")
    out["uptime_s"] = _finite_float(d["uptime_s"], "uptime_s", min_val=0.0)

    if "stat_fields" in d and isinstance(d["stat_fields"], list):
        fields = [int(x) for x in d["stat_fields"]]
    elif "mmc_stat" in d:
        fields = [int(x) for x in str(d["mmc_stat"]).split()]
    elif "sectors_written" in d:
        # Minimal synthetic snapshot specifying sectors_written (+ optional sectors_discarded).
        sw = int(d["sectors_written"])
        if "sectors_discarded" in d:
            sd = int(d["sectors_discarded"])
            fields = [0] * 6 + [sw] + [0] * 6 + [sd, 0]
        else:
            fields = [0] * 6 + [sw] + [0] * 4
    else:
        raise ValueError("snapshot missing mmc_stat or sectors_written")

    if len(fields) < 7 or any(x < 0 for x in fields):
        raise ValueError("mmc_stat has invalid or <7 fields")
    out["stat_fields"] = fields

    trimmed_bytes = 0
    if "trimmed_bytes" in d and d["trimmed_bytes"] not in (None, ""):
        trimmed_bytes = int(d["trimmed_bytes"])
    elif d.get("flash_trimmed"):
        parts = str(d["flash_trimmed"]).split()
        if len(parts) == 2:
            rec_boot, rec_bytes = parts[0], int(parts[1])
            if not out["boot_id"] or rec_boot == out["boot_id"]:
                trimmed_bytes = rec_bytes
        elif len(parts) == 1:
            trimmed_bytes = int(parts[0])
    if trimmed_bytes < 0:
        raise ValueError("trimmed_bytes cannot be negative (%d)" % trimmed_bytes)
    out["trimmed_bytes"] = trimmed_bytes
    return out


def compute_soak_from_snapshots(start_snap, end_snap, label):
    """Compute net flash writes, discard behavior, and MiB/day between start_snap and end_snap."""
    s = _parse_snapshot_dict(start_snap)
    e = _parse_snapshot_dict(end_snap)

    errors = []
    unit = e["unit"] or s["unit"]
    if s["unit"] and e["unit"] and s["unit"] != e["unit"]:
        errors.append("%s start unit %r != end unit %r" % (label, s["unit"], e["unit"]))

    kernel = e["kernel"] or s["kernel"]
    if s["kernel"] and e["kernel"] and s["kernel"] != e["kernel"]:
        errors.append("%s kernel changed mid-soak (%r -> %r)" % (label, s["kernel"], e["kernel"]))

    if not s["boot_id"] or not e["boot_id"]:
        errors.append("%s missing boot_id (cannot verify no mid-soak reboot)" % label)
    elif s["boot_id"] != e["boot_id"]:
        errors.append("%s rebooted mid-soak (boot_id %s -> %s)" % (label, s["boot_id"], e["boot_id"]))

    elapsed_s = e["uptime_s"] - s["uptime_s"]
    if elapsed_s <= 0:
        errors.append("%s non-positive elapsed time (%.2f s)" % (label, elapsed_s))

    s_fields = s["stat_fields"]
    e_fields = e["stat_fields"]
    if len(s_fields) != len(e_fields):
        errors.append("%s stat field count changed (%d -> %d)" % (label, len(s_fields), len(e_fields)))

    raw_sector_delta = e_fields[6] - s_fields[6]
    if raw_sector_delta < 0:
        errors.append("%s sectors_written went backwards (%d -> %d)" % (label, s_fields[6], e_fields[6]))

    raw_written_bytes = max(0, raw_sector_delta) * SECTOR_BYTES
    raw_trim_delta = e["trimmed_bytes"] - s["trimmed_bytes"]
    if raw_trim_delta < 0:
        errors.append(
            "%s trimmed_bytes went backwards (%d -> %d)"
            % (label, s["trimmed_bytes"], e["trimmed_bytes"])
        )
    trim_delta_bytes = max(0, raw_trim_delta)
    has_discard_cols = (
        len(s_fields) >= STAT_FIELDS_WITH_DISCARDS
        and len(e_fields) >= STAT_FIELDS_WITH_DISCARDS
    )

    spontaneous_discard_bytes = 0
    discard_sector_delta = 0
    if has_discard_cols:
        discard_sector_delta = e_fields[13] - s_fields[13]
        if discard_sector_delta < 0:
            errors.append(
                "%s sectors_discarded went backwards (%d -> %d)" % (label, s_fields[13], e_fields[13])
            )
        discard_bytes = max(0, discard_sector_delta) * SECTOR_BYTES
        # Allow a 1 MiB rounding slack around recorded WithFlashTrim byte totals; any unrecorded
        # discard traffic means continuous `discard` mount or unscheduled background trim.
        if discard_bytes > 0 and trim_delta_bytes == 0:
            spontaneous_discard_bytes = discard_bytes
        elif discard_bytes > trim_delta_bytes + int(MIB):
            spontaneous_discard_bytes = discard_bytes - trim_delta_bytes
        net_written_bytes = raw_written_bytes
        trim_mode = "separate_discard_columns"
    else:
        net_written_bytes = max(0, raw_written_bytes - trim_delta_bytes)
        trim_mode = "legacy_field7_minus_trimmed"

    mib_per_day = 0.0
    if elapsed_s > 0:
        mib_per_day = (net_written_bytes / MIB) * (DAY_SECONDS / elapsed_s)

    return {
        "label": label,
        "unit": unit,
        "kernel": kernel,
        "mmc_dev": e["mmc_dev"],
        "stat_field_count": len(e_fields),
        "trim_accounting": trim_mode,
        "elapsed_seconds": elapsed_s,
        "elapsed_hours": elapsed_s / 3600.0,
        "raw_written_bytes": raw_written_bytes,
        "recorded_trim_bytes": trim_delta_bytes,
        "discard_sectors": discard_sector_delta,
        "spontaneous_discard_bytes": spontaneous_discard_bytes,
        "net_written_bytes": net_written_bytes,
        "mib_per_day": mib_per_day,
        "errors": errors,
    }


def _single_snapshot_obj(text, path):
    if text.lstrip().startswith("{"):
        return json.loads(text)
    blocks = _parse_kv_blocks(text)
    if len(blocks) != 1:
        raise ValueError("%s must contain exactly 1 snapshot block, found %d" % (path, len(blocks)))
    return blocks[0]


def load_soak(path, end_path=None, *, label="soak"):
    """Load a soak run from either (start_file, end_file) or a single combined JSON/text file."""
    with open(path, "r", encoding="utf-8") as f:
        text = f.read()

    if end_path is not None:
        with open(end_path, "r", encoding="utf-8") as ef:
            end_text = ef.read()
        s_obj = _single_snapshot_obj(text, path)
        e_obj = _single_snapshot_obj(end_text, end_path)
        return compute_soak_from_snapshots(s_obj, e_obj, label)

    if text.lstrip().startswith("{"):
        data = json.loads(text)
        if "start" in data and "end" in data:
            s_obj = dict(data["start"])
            e_obj = dict(data["end"])
            for k in ("unit", "kernel", "boot_id", "mmc_dev"):
                if k in data:
                    s_obj.setdefault(k, data[k])
                    e_obj.setdefault(k, data[k])
            return compute_soak_from_snapshots(s_obj, e_obj, label)

        # Pre-aggregated JSON summary
        if "elapsed_seconds" in data and data["elapsed_seconds"] is not None:
            elapsed_s = _finite_float(data["elapsed_seconds"], "elapsed_seconds")
        else:
            elapsed_s = _finite_float(data.get("elapsed_hours", 0.0), "elapsed_hours") * 3600.0
        if "bytes_written" in data:
            net_bytes = int(data["bytes_written"])
            if net_bytes < 0:
                raise ValueError("bytes_written cannot be negative (%d)" % net_bytes)
            mib_day = (net_bytes / MIB) * (DAY_SECONDS / elapsed_s) if elapsed_s > 0 else 0.0
        elif "mib_per_day" in data:
            mib_day = _finite_float(data["mib_per_day"], "mib_per_day", min_val=0.0)
            net_bytes = int(round(mib_day * MIB * (elapsed_s / DAY_SECONDS))) if elapsed_s > 0 else 0
        else:
            raise ValueError("%s JSON requires start/end, bytes_written, or mib_per_day" % path)

        errs = []
        if elapsed_s <= 0:
            errs.append("%s non-positive elapsed_seconds (%.2f)" % (label, elapsed_s))
        return {
            "label": label,
            "unit": str(data.get("unit", "")).strip(),
            "kernel": str(data.get("kernel", "")).strip(),
            "mmc_dev": str(data.get("mmc_dev", "mmcblk0")).strip() or "mmcblk0",
            "stat_field_count": int(data.get("stat_field_count", 17)),
            "trim_accounting": str(data.get("trim_accounting", "summary")),
            "elapsed_seconds": elapsed_s,
            "elapsed_hours": elapsed_s / 3600.0,
            "raw_written_bytes": net_bytes,
            "recorded_trim_bytes": int(data.get("recorded_trim_bytes", 0)),
            "discard_sectors": int(data.get("discard_sectors", 0)),
            "spontaneous_discard_bytes": int(data.get("spontaneous_discard_bytes", 0)),
            "net_written_bytes": net_bytes,
            "mib_per_day": mib_day,
            "errors": errs,
        }

    blocks = _parse_kv_blocks(text)
    if len(blocks) != 2:
        raise ValueError(
            "%s must contain exactly 2 snapshot blocks (start and end), found %d"
            % (path, len(blocks))
        )
    return compute_soak_from_snapshots(blocks[0], blocks[1], label)


def compare_soaks(
    baseline,
    candidate,
    *,
    max_increase_pct=10.0,
    min_hours=24.0,
    allow_different_unit=False,
):
    """Evaluate candidate soak vs baseline soak (docs/mainline-plan.md Rule 8 and docs/security.md).

    Returns (errors, text_report, result_dict).
    """
    max_increase_pct = _finite_float(max_increase_pct, "max_increase_pct", min_val=0.0)
    min_hours = _finite_float(min_hours, "min_hours", min_val=0.0)
    if min_hours <= 0:
        raise ValueError("min_hours must be > 0")

    errors = list(baseline["errors"]) + list(candidate["errors"])

    if not allow_different_unit:
        if not baseline["unit"] or not candidate["unit"]:
            errors.append(
                "missing unit identifier (baseline=%r, candidate=%r); capture with --print-capture-cmd or pass --allow-different-unit"
                % (baseline["unit"], candidate["unit"])
            )
        elif baseline["unit"] != candidate["unit"]:
            errors.append(
                "unit mismatch: baseline=%r vs candidate=%r (both soaks must run on the same physical unit)"
                % (baseline["unit"], candidate["unit"])
            )

    for run in (baseline, candidate):
        if not math.isfinite(run["elapsed_hours"]) or run["elapsed_hours"] + 1e-9 < min_hours:
            errors.append(
                "%s soak duration %.2f h is shorter than required minimum %.2f h"
                % (run["label"], run["elapsed_hours"], min_hours)
            )
        if run["spontaneous_discard_bytes"] > 0:
            errors.append(
                "%s recorded %d spontaneous discard bytes outside scheduled fstrim (check for discard mount option)"
                % (run["label"], run["spontaneous_discard_bytes"])
            )

    b_rate = _finite_float(baseline["mib_per_day"], "baseline mib_per_day", min_val=0.0)
    c_rate = _finite_float(candidate["mib_per_day"], "candidate mib_per_day", min_val=0.0)
    delta_mib = c_rate - b_rate

    if b_rate <= 0:
        if c_rate > 0:
            pct_change = float("inf")
            max_allowed = 0.0
            errors.append(
                "baseline rate is 0.00 MiB/day while candidate wrote %.2f MiB/day" % c_rate
            )
        else:
            pct_change = 0.0
            max_allowed = 0.0
    else:
        pct_change = ((c_rate - b_rate) / b_rate) * 100.0
        max_allowed = b_rate * (1.0 + max_increase_pct / 100.0)
        if c_rate > max_allowed + 1e-9:
            errors.append(
                "candidate %.2f MiB/day exceeds baseline %.2f MiB/day by +%.2f%% (limit +%.2f%%, max %.2f MiB/day)"
                % (c_rate, b_rate, pct_change, max_increase_pct, max_allowed)
            )

    status = "FAIL" if errors else "PASS"
    unit_name = candidate["unit"] or baseline["unit"] or "(unspecified)"
    pct_str = "inf" if pct_change == float("inf") else ("%+.2f%%" % pct_change)

    lines = [
        "# TECHO5 eMMC Daily Writes Comparison",
        "unit: %s" % unit_name,
        "status: %s" % status,
        "max_allowed_increase_pct: +%.2f%%" % max_increase_pct,
        "min_soak_hours: %.2f" % min_hours,
        "baseline_kernel: %s" % (baseline["kernel"] or "(unspecified)"),
        "baseline_elapsed_hours: %.2f" % baseline["elapsed_hours"],
        "baseline_trim_accounting: %s" % baseline["trim_accounting"],
        "baseline_mib_per_day: %.2f" % b_rate,
        "candidate_kernel: %s" % (candidate["kernel"] or "(unspecified)"),
        "candidate_elapsed_hours: %.2f" % candidate["elapsed_hours"],
        "candidate_trim_accounting: %s" % candidate["trim_accounting"],
        "candidate_mib_per_day: %.2f" % c_rate,
        "delta_mib_per_day: %+.2f" % delta_mib,
        "delta_pct: %s" % pct_str,
        "max_allowed_mib_per_day: %.2f" % max_allowed,
        "",
        "| Run | Kernel | Soak (hours) | Net Written (MiB) | Rate (MiB/day) | Trim Accounting |",
        "| --- | --- | ---: | ---: | ---: | --- |",
        "| Today (baseline) | `%s` | %.2f | %.2f | **%.2f** | `%s` |"
        % (
            baseline["kernel"] or "baseline",
            baseline["elapsed_hours"],
            baseline["net_written_bytes"] / MIB,
            b_rate,
            baseline["trim_accounting"],
        ),
        "| New (candidate) | `%s` | %.2f | %.2f | **%.2f** (%s) | `%s` |"
        % (
            candidate["kernel"] or "candidate",
            candidate["elapsed_hours"],
            candidate["net_written_bytes"] / MIB,
            c_rate,
            pct_str,
            candidate["trim_accounting"],
        ),
    ]
    if errors:
        lines.extend(["", "## Failures"])
        for err in errors:
            lines.append("- FAIL: %s" % err)

    report_text = "\n".join(lines) + "\n"
    result = {
        "unit": unit_name,
        "status": status,
        "max_increase_pct": max_increase_pct,
        "min_hours": min_hours,
        "baseline": baseline,
        "candidate": candidate,
        "delta_mib_per_day": delta_mib,
        "delta_pct": None if pct_change == float("inf") else pct_change,
        "max_allowed_mib_per_day": max_allowed,
        "errors": errors,
    }
    return errors, report_text, result


def main(argv=None):
    ap = argparse.ArgumentParser(
        description=__doc__,
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    ap.add_argument("--print-capture-cmd", action="store_true",
                    help="print the read-only on-device snapshot command and exit")
    ap.add_argument("--baseline",
                    help="today's kernel combined soak file (2-block snapshot or JSON)")
    ap.add_argument("--baseline-start",
                    help="today's kernel start snapshot file")
    ap.add_argument("--baseline-end",
                    help="today's kernel end snapshot file")
    ap.add_argument("--candidate",
                    help="new mainline kernel combined soak file (2-block snapshot or JSON)")
    ap.add_argument("--candidate-start",
                    help="new mainline kernel start snapshot file")
    ap.add_argument("--candidate-end",
                    help="new mainline kernel end snapshot file")
    ap.add_argument("--max-increase-pct", type=float, default=10.0,
                    help="maximum allowed percentage increase over baseline (default: 10.0)")
    ap.add_argument("--min-hours", type=float, default=24.0,
                    help="minimum soak duration in hours for each kernel (default: 24.0)")
    ap.add_argument("--allow-different-unit", action="store_true",
                    help="override same-unit check (not allowed for official stage sign-off)")
    ap.add_argument("-o", "--output",
                    help="write comparison report to PATH")
    ap.add_argument("--json", dest="json_out",
                    help="write structured JSON result to PATH")
    args = ap.parse_args(argv)

    if args.print_capture_cmd:
        print(CAPTURE_CMD)
        return 0

    has_b_single = bool(args.baseline)
    has_b_pair = bool(args.baseline_start and args.baseline_end)
    has_c_single = bool(args.candidate)
    has_c_pair = bool(args.candidate_start and args.candidate_end)
    if not (has_b_single ^ has_b_pair) or not (has_c_single ^ has_c_pair):
        ap.error(
            "provide --baseline (or --baseline-start + --baseline-end) and "
            "--candidate (or --candidate-start + --candidate-end)"
        )

    try:
        if has_b_single:
            b_soak = load_soak(args.baseline, label="baseline")
        else:
            b_soak = load_soak(args.baseline_start, args.baseline_end, label="baseline")

        if has_c_single:
            c_soak = load_soak(args.candidate, label="candidate")
        else:
            c_soak = load_soak(args.candidate_start, args.candidate_end, label="candidate")
        errors, report_text, result = compare_soaks(
            b_soak,
            c_soak,
            max_increase_pct=args.max_increase_pct,
            min_hours=args.min_hours,
            allow_different_unit=args.allow_different_unit,
        )
    except (OSError, ValueError, KeyError, json.JSONDecodeError) as e:
        print("FAIL: %s" % e, file=sys.stderr)
        return 1

    if args.output:
        os.makedirs(os.path.dirname(os.path.abspath(args.output)), exist_ok=True)
        with open(args.output, "w", encoding="utf-8", newline="\n") as f:
            f.write(report_text)
    else:
        sys.stdout.write(report_text)

    if args.json_out:
        os.makedirs(os.path.dirname(os.path.abspath(args.json_out)), exist_ok=True)
        with open(args.json_out, "w", encoding="utf-8", newline="\n") as f:
            json.dump(result, f, indent=2, sort_keys=True)
            f.write("\n")

    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())

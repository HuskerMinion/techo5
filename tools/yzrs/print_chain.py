"""TECHO5 phase 3C-2: the print chain behind the cc launcher.

A request that asks for a print (「クロード、工具掛けの穴の間隔を 26 にして刷って」) runs cc
with the SolidCraft MCP server and nothing else beyond the usual file tools. cc may only
change the named parameters of a design copied into its work folder and export a 3MF
there. The launcher, not cc, then slices (Bambu Studio CLI with the A1 mini profiles of
tools\\bambu, arranged on the bed, orientation kept), runs gcode_check, and waits. Only a
later 「クロード、送って」 spoken in an F8 turn (never a wake word turn) sends that one
file to the printer with bambu.py upload, within 10 minutes. Starting the print stays
on the printer's own screen, by a person.

SolidCraft can open a design anywhere and save next to it, so every SolidCraft call
also goes through `guard` (a PreToolUse hook passed with --settings, which --restricted
still applies): any path outside the work folder, and any SolidCraft tool outside the
list, is denied. The launcher tries the guard before each run and runs nothing if it
does not deny.

    python print_chain.py guard     the hook (reads the hook JSON on stdin; exit 2 denies)

Standard library only.
"""
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

PRINT_WORDS = ("印刷", "プリントして", "プリントする", "刷って", "刷る", "刷り", "スライス")
CONFIRM_WORDS = ("送って", "送信して", "プリンターに送って", "プリンタに送って")
SOLIDCRAFT = ("open", "documents", "inspect_design", "check_parameters", "set_parameter", "measure", "save", "export")
PREFIX = "mcp__solidcraft__"
ALLOWED_TOOLS = tuple(PREFIX + name for name in SOLIDCRAFT)
NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9_-]{0,63}")
COPY_SUFFIXES = (".sc", ".md")
COPY_MAX = 32 * 1024 * 1024
EXPORT_MAX = 64 * 1024 * 1024
CONFIRM_SECONDS = 600
PRINT_RUNS_A_DAY = 3
UPLOADS_A_DAY = 3
STUDIO = r"C:\Program Files\Bambu Studio\bambu-studio.exe"
BED = "Textured PEI Plate"
EXTRA_PROCESS_KEYS = {"brim_type"}  # as in bambu.py: absent from the flattened profile, still settable
NO_WINDOW = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}


def plain(text):
    return re.sub(r"[\s、。,.!！?？「」『』]", "", text)


def is_confirm(text):
    return plain(text) in CONFIRM_WORDS


def is_print(text):
    words = plain(text)
    return any(w in words for w in PRINT_WORDS)


def inside(path, folder):
    return path == folder or folder in path.parents


def path_values(value, key=""):
    """Every string under a key that names a file or folder, at any depth."""
    named = any(w in key.lower() for w in ("path", "file", "dir", "folder"))
    if isinstance(value, str):
        return [value] if named else []
    if isinstance(value, list):
        return [v for item in value for v in path_values(item, key)]
    if isinstance(value, dict):
        return [v for k, item in value.items() for v in path_values(item, str(k))]
    return []


def judge(data):
    """None to let a hook call through, else the reason to deny it."""
    tool = data.get("tool_name")
    if not isinstance(tool, str) or not tool.startswith(PREFIX):
        return None  # not ours: the permission rules decide
    if tool[len(PREFIX):] not in SOLIDCRAFT:
        return "this SolidCraft tool is not allowed here"
    folder = Path(data["cwd"]).resolve()
    tool_input = data.get("tool_input") or {}
    if not isinstance(tool_input, dict):
        return "unexpected tool input"
    for raw in path_values(tool_input):
        path = Path(raw)
        path = (path if path.is_absolute() else folder / path).resolve()
        if not inside(path, folder):
            return "paths must stay inside the work folder"
    return None


def guard(stdin=None, stderr=None):
    stdin, stderr = stdin or sys.stdin, stderr or sys.stderr
    try:
        reason = judge(json.loads(stdin.read()))
    except Exception:
        reason = "hook input not understood"
    if reason:
        print(reason, file=stderr)
        return 2
    return 0


class SliceError(Exception):
    pass


class Chain:
    """The fixed steps the launcher runs. `run` is subprocess.run (tests pass a fake)."""

    def __init__(self, cfg, run=subprocess.run):
        self.bambu = Path(cfg["bambu"])
        self.models = Path(cfg["models"])
        self.solidcraft = cfg["solidcraft"]
        self.studio = cfg.get("studio") or STUDIO
        self.python = cfg.get("python") or str(self.bambu / ".venv" / "Scripts" / "python.exe")
        self.runs = cfg.get("runs", PRINT_RUNS_A_DAY)
        self.uploads = cfg.get("uploads", UPLOADS_A_DAY)
        self.run = run

    @staticmethod
    def hook_python():
        """python.exe beside a pythonw.exe: the hook needs stdin and stderr."""
        exe = Path(sys.executable)
        console = exe.with_name("python.exe")
        return console if exe.name.lower() == "pythonw.exe" and console.is_file() else exe

    def guard_command(self):
        return '"' + self.hook_python().as_posix() + '" "' + Path(__file__).resolve().as_posix() + '" guard'

    def guard_ok(self, folder):
        """The hook must deny a path outside the folder, and let one inside through,
        before cc gets SolidCraft."""
        def answer(path):
            probe = {"tool_name": PREFIX + "open", "cwd": str(folder), "tool_input": {"path": path}}
            done = self.run([str(self.hook_python()), str(Path(__file__).resolve()), "guard"],
                input=json.dumps(probe).encode("utf-8"), capture_output=True, timeout=60, **NO_WINDOW)
            return done.returncode
        try:
            return answer(str(self.models / "x.sc")) == 2 and answer("models/x.sc") == 0
        except (OSError, subprocess.TimeoutExpired):
            return False

    def copy_models(self, dest):
        """Copies every design folder (its .sc and .md files) into dest; returns the names."""
        names = []
        for folder in sorted(p for p in self.models.iterdir() if p.is_dir() and NAME.fullmatch(p.name)):
            files = [f for f in folder.iterdir() if f.is_file() and f.suffix.lower() in COPY_SUFFIXES
                and f.stat().st_size <= COPY_MAX]
            if not any(f.suffix.lower() == ".sc" for f in files):
                continue
            (dest / folder.name).mkdir(parents=True, exist_ok=True)
            for f in files:
                shutil.copyfile(f, dest / folder.name / f.name)
            names.append(folder.name)
        return names

    def run_files(self, folder, state):
        """The MCP config (SolidCraft only, allowed to write in folder) and the settings
        that carry the guard. Both live in the launcher's state folder, out of cc's reach."""
        state.mkdir(parents=True, exist_ok=True)
        mcp = {"mcpServers": {"solidcraft": {"type": "stdio", "command": self.solidcraft,
            "args": ["mcp", "--allow-path", str(folder)]}}}
        settings = {"hooks": {"PreToolUse": [{"matcher": PREFIX + ".*",
            "hooks": [{"type": "command", "command": self.guard_command(), "timeout": 30}]}]}}
        mcp_path, settings_path = state / "print-mcp.json", state / "print-settings.json"
        mcp_path.write_text(json.dumps(mcp), encoding="utf-8")
        settings_path.write_text(json.dumps(settings), encoding="utf-8")
        return mcp_path, settings_path

    def overrides(self, model):
        path = self.models / model / "overrides.json"
        return path if path.is_file() else None

    def slice(self, src, stem, overrides, seconds):
        """Slices src into bambu\\out\\<stem>\\<stem>.gcode.3mf: arranged on the bed, the
        design's orientation kept (no --orient), as bambu.py slices with these profiles."""
        prof = self.bambu / "profiles"
        out = self.bambu / "out" / stem
        out.mkdir(parents=True, exist_ok=True)
        process = prof / "process.json"
        if overrides:
            data = json.loads(process.read_text(encoding="utf-8"))
            changes = json.loads(Path(overrides).read_text(encoding="utf-8"))
            if not isinstance(changes, dict) or [k for k in changes if k not in data and k not in EXTRA_PROCESS_KEYS]:
                raise SliceError("overrides")
            data.update(changes)
            process = out / "process_override.json"
            process.write_text(json.dumps(data, ensure_ascii=False, indent=4), encoding="utf-8")
        name = stem + ".gcode.3mf"
        result = out / "result.json"
        result.unlink(missing_ok=True)
        cmd = [self.studio, "--arrange", "1", "--curr-bed-type", BED,
            "--load-settings", f"{prof / 'machine.json'};{process}", "--load-filaments", str(prof / "filament.json"),
            "--slice", "0", "--outputdir", str(out), "--export-3mf", name, str(src)]
        try:
            self.run(cmd, capture_output=True, timeout=seconds, **NO_WINDOW)
            res = json.loads(result.read_text(encoding="utf-8"))
        except (OSError, ValueError, subprocess.TimeoutExpired):
            raise SliceError("slicer")
        if res.get("return_code") != 0 or not res.get("sliced_plates") or not (out / name).is_file():
            raise SliceError("slicer")
        plates = res["sliced_plates"]
        minutes = sum(p["total_predication"] for p in plates) / 60
        grams = sum(f["total_used_g"] for p in plates for f in p["filaments"])
        return {"file": out / name, "minutes": round(minutes), "grams": round(grams, 1), "plates": len(plates)}

    def check(self, path):
        """gcode_check.py: every plate inside the A1 mini's travel."""
        try:
            done = self.run([self.python, "-X", "utf8", str(self.bambu / "gcode_check.py"), str(path)],
                cwd=str(self.bambu), capture_output=True, timeout=120, **NO_WINDOW)
        except (OSError, subprocess.TimeoutExpired):
            return False
        return done.returncode == 0

    def produced(self, path):
        """A sliced file the launcher made, so a pending upload never points elsewhere."""
        path = Path(path).resolve()
        return path.is_file() and inside(path, (self.bambu / "out").resolve()) and path.name.endswith(".gcode.3mf")

    def upload(self, path):
        """bambu.py upload (which runs gcode_check again and refuses on NG)."""
        if not self.produced(path):
            return False
        try:
            done = self.run([self.python, "-X", "utf8", "bambu.py", "upload", str(path)], cwd=str(self.bambu),
                capture_output=True, timeout=300, **NO_WINDOW)
        except (OSError, subprocess.TimeoutExpired):
            return False
        lines = done.stdout.decode("utf-8", "replace").strip().splitlines()
        return done.returncode == 0 and bool(lines) and lines[-1].startswith("uploaded ") and lines[-1].endswith(" OK")


if __name__ == "__main__":
    if sys.argv[1:] == ["guard"]:
        sys.exit(guard())
    print(__doc__)
    sys.exit(1)

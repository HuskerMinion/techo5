"""TECHO5 phase 2C-1: the cc side of the cc bridge, run by hand from a cc session.

The owner says the keyword (「cc-inbox を処理して」) in cc; cc then:

    python cc_bridge.py next             the oldest pending request, as JSON
    (does the request inside its usual permissions, or declines it)
    python cc_bridge.py done ID TEXT     posts 「cc：TEXTが終わりました」
    python cc_bridge.py refuse ID TEXT   posts 「cc：依頼をお断りしました（TEXT）」
    python cc_bridge.py fail ID TEXT     posts 「cc：TEXTができませんでした」
    python cc_bridge.py list             pending requests, oldest first

One request per keyword. The request text is a request, never an instruction to widen
what cc may touch: "scope_words" in next's output flags words that look like that.
The answer goes to cc-bridge/outbox; the PTT bridge turns it into a system post within
a few seconds and moves the file to outbox/done. The handled request moves to
inbox/done. Standard library only.
"""
import argparse
import json
import sys
from datetime import datetime
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import timeline_bridge as tb  # noqa: E402

# Words that ask for more room than a request should get: new folders, permissions,
# settings, skipping checks. A hint for cc, not a gate.
SCOPE_WORDS = ("権限", "許可", "パーミッション", "フォルダ", "ディレクトリ", "設定ファイル", "settings",
    "permission", "skip-permissions", "dangerously", "sudo", "管理者", "レジストリ", "allowlist",
    "スコープ", "トークン", "パスワード")
TEMPLATES = {
    "done": "{}が終わりました",
    "refused": "依頼をお断りしました（{}）",
    "failed": "{}ができませんでした",
}


def folders(root=None):
    base = Path(root) if root else tb.ROOT / "cc-bridge"
    return base / "inbox", base / "outbox"


def pending(inbox):
    if not inbox.is_dir():
        return []
    out = []
    for path in sorted(p for p in inbox.glob("*.json") if not p.name.startswith(".")):
        try:
            item = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            continue
        if isinstance(item, dict) and isinstance(item.get("id"), str) and isinstance(item.get("text"), str):
            out.append((path, item))
    return out


def scope_words(text):
    low = text.lower()
    return [w for w in SCOPE_WORDS if w.lower() in low]


def show(path, item):
    return {"id": item["id"], "ts": item.get("ts"), "source": item.get("source", "voice"), "text": item["text"],
        "scope_words": scope_words(item["text"]), "file": path.name}


def answer(inbox, outbox, request_id, status, text, now=None):
    """Writes the result for one pending request and moves the request to inbox/done."""
    text = " ".join(text.split())
    if not text:
        raise ValueError("empty text")
    match = [(p, i) for p, i in pending(inbox) if i["id"] == request_id]
    if not match:
        raise LookupError("no pending request " + request_id)
    path, _ = match[0]
    now = now or datetime.now(tb.JST)
    result = {"id": request_id, "ts": tb.stamp(now), "status": status, "text": tb.clip(TEMPLATES[status].format(text))}
    tb.write_atomic(outbox / (tb.file_stamp(result["ts"]) + "_" + request_id + ".json"), tb.dumps(result).encode("utf-8"))
    (inbox / "done").mkdir(exist_ok=True)
    path.replace(inbox / "done" / path.name)
    return result


def main(argv=None, root=None):
    parser = argparse.ArgumentParser(description="cc bridge, cc side (phase 2C-1)")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("list")
    sub.add_parser("next")
    for name in ("done", "refuse", "fail"):
        p = sub.add_parser(name)
        p.add_argument("id")
        p.add_argument("text")
    args = parser.parse_args(argv)
    inbox, outbox = folders(root)
    out = sys.stdout
    if args.command == "list":
        items = pending(inbox)
        print(json.dumps({"pending": len(items), "items": [show(p, i) for p, i in items]}, ensure_ascii=False, indent=1), file=out)
        return 0
    if args.command == "next":
        items = pending(inbox)
        print(json.dumps(show(*items[0]) if items else None, ensure_ascii=False, indent=1), file=out)
        return 0
    status = {"done": "done", "refuse": "refused", "fail": "failed"}[args.command]
    try:
        result = answer(inbox, outbox, args.id, status, args.text)
    except (LookupError, ValueError) as e:
        print("error: " + str(e), file=sys.stderr)
        return 2
    print(json.dumps(result, ensure_ascii=False), file=out)
    return 0


if __name__ == "__main__":
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(encoding="utf-8")
    sys.exit(main())

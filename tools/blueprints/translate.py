#!/usr/bin/env python3
"""Make the blueprints in other languages from the English ones and blueprints/translations/<language>.json.

    python3 tools/blueprints/translate.py           write blueprints/automation/techo5/<language>/
    python3 tools/blueprints/translate.py --check   change nothing; fail if a file is missing or out of date

Home Assistant has no translations for blueprints, so each language is a copy. The English blueprint is the
only one edited by hand. A language file holds, for each blueprint, the English text and its translation, and
under "*" the texts several blueprints share. Everything not in the file stays as it is in English. A blueprint
a language has no texts of its own for isn't made.
"""
import json
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
ENGLISH = ROOT / 'blueprints' / 'automation' / 'techo5'
TEXTS = ROOT / 'blueprints' / 'translations'
NOTE = '# Made by tools/blueprints/translate.py. Edit blueprints/translations/{}.json instead.\n'


def find(english, src):
    """Where english is in src. A line break in src counts as a space, and a text that starts with a field's
    name ("name: When") has to be the whole line."""
    want = r'\s+'.join(re.escape(w) for w in english.split())
    if re.match(r'[a-z_]+: ', english):
        want = r'(?<![^ \t\n])' + want + r'(?=[ \t]*$)'
    return [(m.start(), m.end()) for m in re.finditer(want, src, re.M)]


def translate(name, texts, shared, lang, used):
    src = (ENGLISH / (name + '.yaml')).read_text(encoding='utf-8')
    spots = []
    for english, word in {**shared, **texts}.items():
        at = find(english, src)
        if at:
            used.add(english)
        if not at and english in texts:
            raise ValueError(f'{lang}: {name}: not in the English blueprint any more: {english!r}')
        if '\n' in english + word:
            raise ValueError(f'{lang}: {name}: a text has to be one line: {english!r}')
        if not word:
            continue
        spots += [(a, b, word) for a, b in at]
    # A longer text wins over a shorter one inside it.
    taken, out, pos = [], [], 0
    for a, b, word in sorted(spots, key=lambda s: (s[0] - s[1], s[0])):
        if all(b <= c or a >= d for c, d, _ in taken):
            taken.append((a, b, word))
    for a, b, word in sorted(taken):
        out += [src[pos:a], word]
        pos = b
    text = ''.join(out) + src[pos:]
    path = f'blueprints/automation/techo5/{name}.yaml'
    return NOTE.format(lang) + text.replace(path, path.replace('/techo5/', f'/techo5/{lang}/'))


def main():
    check, bad, made = '--check' in sys.argv[1:], [], 0
    for file in sorted(TEXTS.glob('*.json')):
        lang, want, used = file.stem, {}, set()
        texts = json.loads(file.read_text(encoding='utf-8'))
        shared = texts.pop('*', {})
        for name, own in texts.items():
            try:
                want[name + '.yaml'] = translate(name, own, shared, lang, used)
            except (ValueError, OSError) as e:
                bad.append(str(e))
        bad += [f'{lang}: *: in none of its blueprints: {e!r}' for e in shared if e not in used]
        folder = ENGLISH / lang
        for name, text in want.items():
            made += 1
            path = folder / name
            if path.exists() and path.read_text(encoding='utf-8') == text:
                continue
            if check:
                bad.append(f'{path.relative_to(ROOT)} is out of date')
            else:
                folder.mkdir(exist_ok=True)
                path.write_text(text, encoding='utf-8', newline='\n')
        bad += [f'{p.relative_to(ROOT)} has no texts' for p in sorted(folder.glob('*.yaml')) if p.name not in want]
    print(f'{made} translated blueprints', *bad, sep='\n')
    return 1 if bad else 0


if __name__ == '__main__':
    sys.exit(main())

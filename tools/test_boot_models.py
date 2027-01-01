#!/usr/bin/env python3
"""Offline tests for boot.sh's stock wake word copy-back (copy_image_models).

    python3 tools/test_boot_models.py
"""
import os
import subprocess
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
BOOT = os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'boot.sh')


class BootModels(unittest.TestCase):
    def run_sh(self, script):
        env = dict(os.environ, BOOT=BOOT)
        r = subprocess.run(['sh', '-c', script], env=env, capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    def test_boot_sh_syntax(self):
        r = subprocess.run(['sh', '-n', BOOT], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)

    def test_skips_marked_and_existing_copies_unmarked(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            src="$d/src"
            dst="$d/dst"
            mkdir -p "$src" "$dst"
            printf 'stock-nabu' > "$src/okay_nabu.tflite"
            printf '{"wake_word":"Okay Nabu"}' > "$src/okay_nabu.json"
            printf 'stock-alexa' > "$src/alexa.tflite"
            printf '{"wake_word":"Alexa"}' > "$src/alexa.json"
            printf 'stock-jarvis' > "$src/hey_jarvis.tflite"
            printf '{"wake_word":"Hey Jarvis"}' > "$src/hey_jarvis.json"

            # alexa was removed on the setup page; hey_jarvis was replaced with the owner's own.
            : > "$dst/alexa.removed"
            : > "$dst/hey_jarvis.removed"
            printf 'own-jarvis' > "$dst/hey_jarvis.tflite"
            printf '{"wake_word":"Hey Jarvis","techo5_uploaded":true}' > "$dst/hey_jarvis.json"

            log() { echo "log: $*"; }
            eval "$(sed -n '/^copy_image_models() {/,/^}/p' "$BOOT")"
            copy_image_models "$src" "$dst"

            [ -f "$dst/okay_nabu.tflite" ] && [ -f "$dst/okay_nabu.json" ] && echo "NABU_COPIED"
            [ ! -e "$dst/alexa.tflite" ] && [ ! -e "$dst/alexa.json" ] && echo "ALEXA_SKIPPED"
            [ "$(cat "$dst/hey_jarvis.tflite")" = "own-jarvis" ] && echo "JARVIS_KEPT"

            # Clearing alexa.removed lets the next boot copy alexa back.
            rm -f "$dst/alexa.removed"
            copy_image_models "$src" "$dst"
            [ "$(cat "$dst/alexa.tflite")" = "stock-alexa" ] && [ -f "$dst/alexa.json" ] && echo "ALEXA_RESTORED"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('NABU_COPIED\n', out)
        self.assertIn('ALEXA_SKIPPED\n', out)
        self.assertIn('JARVIS_KEPT\n', out)
        self.assertIn('ALEXA_RESTORED\n', out)

    def test_empty_source_dir_is_safe(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            mkdir -p "$d/src" "$d/dst"
            log() { echo "log: $*"; }
            eval "$(sed -n '/^copy_image_models() {/,/^}/p' "$BOOT")"
            copy_image_models "$d/src" "$d/dst"
            [ -z "$(ls -A "$d/dst")" ] && echo "EMPTY_OK"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('EMPTY_OK\n', out)


if __name__ == '__main__':
    unittest.main()

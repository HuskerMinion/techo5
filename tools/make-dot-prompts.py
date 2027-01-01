"""Makes the spoken prompts a screenless device (an Echo Dot, an Echo 2nd gen) says while it is set up
over Bluetooth (echod/internal/feature/improv/say), and those of the sign-in on a network that wants one on
a web page (echod/internal/feature/portal/say). Run it after changing a line below.

Spoken by Piper (https://github.com/OHF-Voice/piper1-gpl) with the LJSpeech voice, whose recordings are
in the public domain (its MODEL_CARD), so the clips are too. Improv's are written as raw 16-bit mono PCM
at 16 kHz, the sign-in's as 8-bit mu-law at 16 kHz (half the size, for more of them) with the quiet
trimmed off both ends, since the daemon puts its own pauses between them; it raises both to the
speaker's rate.

    python3 -m venv ~/piper-venv && . ~/piper-venv/bin/activate && pip install piper-tts soxr numpy
    # en_US-ljspeech-high.onnx and .onnx.json from huggingface.co/rhasspy/piper-voices, en/en_US/ljspeech/high
    python3 tools/make-dot-prompts.py ~/piper-voices/en_US-ljspeech-high.onnx
"""
import os
import sys

import numpy as np
import soxr
from piper import PiperVoice

# The name of each clip, and what it says. Short and plain: it is heard once, by someone holding a phone.
LINES = {
    'offer': "I'm ready for Wi-Fi. Send it from the Home Assistant app, or from improv wifi dot com.",
    'offer_press': ("I'm ready for Wi-Fi. Send it from the Home Assistant app, or from improv wifi dot com. "
                    "Then press any button on me."),
    'joined_setup': "I'm on Wi-Fi. Add me in Home Assistant, under Devices and services.",
    'failed': "I couldn't join that network. Check the password, and send it again.",
}

# The sign-in's (feature/portal, device.go): what it says when a network wants a sign-in on a web page, and
# the hotspot's name and password, a character at a time. The name is TECHO5- and four hex digits, so
# the letters a to f are here too; the password is digits only. The notice goes in say/, which every Dot
# carries; the rest in say/hotspot/, which the builds of the Dots that open the hotspot do (all but the Dot
# 5th gen's; PORTAL_EVERY_DOT).
PORTAL_LINES = {
    'offer': ("This Wi-Fi network wants you to sign in on a web page. "
              "To sign in with your phone, hold my action button for a second."),
    'notice': ("This Wi-Fi network wants you to sign in on a web page, and I can't open one for you. "
               "Register my Wi-Fi address with the network, or use a travel router."),
    'started': "I've made a Wi-Fi network for your phone. Join it, and sign in on the page that opens.",
    'name': "The network is T, E, C, H, O, five,",
    'dash': "dash,",
    'password': "The password is,",
    'again': "Press my action button to hear this again, or hold it to stop.",
    'online': "You're signed in. I'm online, and my Wi-Fi network for your phone is off.",
    'time': ("Ten minutes are up, so my Wi-Fi network for your phone is off. "
             "Hold my action button to start it again."),
    'stopped': "My Wi-Fi network for your phone is off.",
    'bluetooth': "Turn off Bluetooth to hear the password.",
    'failed': ("My Wi-Fi network for your phone could not start. "
               "Register my Wi-Fi address with the network, or use a travel router."),
}
for d, word in enumerate(('zero', 'one', 'two', 'three', 'four', 'five', 'six', 'seven', 'eight', 'nine')):
    PORTAL_LINES['c%d' % d] = word + '.'
for letter, word in zip('abcdef', ('Ay.', 'Bee.', 'See.', 'Dee.', 'Ee.', 'Eff.')):
    PORTAL_LINES['c' + letter] = word

# The sign-in's clips every Dot carries: the others are the hotspot's.
PORTAL_EVERY_DOT = ('notice',)

RATE = 16000
FEATURE = os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'echod', 'internal', 'feature')
OUT = os.path.join(FEATURE, 'improv', 'say')
PORTAL_OUT = os.path.join(FEATURE, 'portal', 'say')


def speak(voice, text):
    """text spoken, as float samples at RATE."""
    parts, rate = [], None
    for chunk in voice.synthesize(text):
        parts.append(np.frombuffer(chunk.audio_int16_bytes, dtype=np.int16))
        rate = chunk.sample_rate
    audio = np.concatenate(parts).astype(np.float32) / 32768
    return soxr.resample(audio, rate, RATE)


def trim(audio):
    """audio without the quiet at either end, keeping 40 ms of each."""
    loud = np.nonzero(np.abs(audio) > 0.01 * max(np.max(np.abs(audio)), 1e-6))[0]
    if len(loud) == 0:
        return audio
    keep = RATE // 25
    return audio[max(loud[0] - keep, 0):loud[-1] + keep]


def ulaw(audio):
    """float samples as G.711 mu-law bytes, as echod's lib/g711 decodes them."""
    s = np.clip(audio, -1, 1) * 32767
    sign = np.where(s < 0, 0x80, 0).astype(np.int32)
    mag = np.minimum(np.abs(s).astype(np.int32), 32635) + 0x84
    exp = np.floor(np.log2(mag)).astype(np.int32) - 7
    exp = np.clip(exp, 0, 7)
    mant = (mag >> (exp + 3)) & 0x0F
    return (~(sign | (exp << 4) | mant) & 0xFF).astype(np.uint8).tobytes()


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    voice = PiperVoice.load(sys.argv[1])
    os.makedirs(OUT, exist_ok=True)
    for name, text in LINES.items():
        audio = speak(voice, text)
        # A quarter second of quiet before it, so it does not run into the tone it follows.
        audio = np.concatenate([np.zeros(RATE // 4, np.float32), audio])
        pcm = (np.clip(audio, -1, 1) * 32767).astype('<i2').tobytes()
        with open(os.path.join(OUT, name + '.pcm'), 'wb') as f:
            f.write(pcm)
        print('%s: %.1f seconds' % (name, len(pcm) / 2 / RATE))
    for name, text in PORTAL_LINES.items():
        out = PORTAL_OUT if name in PORTAL_EVERY_DOT else os.path.join(PORTAL_OUT, 'hotspot')
        os.makedirs(out, exist_ok=True)
        data = ulaw(trim(speak(voice, text)))
        with open(os.path.join(out, name + '.ulaw'), 'wb') as f:
            f.write(data)
        print('portal %s: %.1f seconds' % (name, len(data) / RATE))


if __name__ == '__main__':
    main()

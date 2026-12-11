# Plan: room audio for add-ons (mic1)

Status: shipped in v1.6.69; the reference is [addon-api.md](addon-api.md#room-audio-mic1). The plan
below is kept for history; `mic.state` has no `released` reason, only `started`, `stopped` and `muted`.

Approved by the owner on 2026-12-08, for add-ons that listen to the room on the device, such as
calin2k's techo5-sound-ai (a room sound classifier: smoke alarm, glass breaking, a baby crying), which
today has to replace the External ASP helper, run as root and be installed by hand. With mic1 it runs
as a catalog add-on, as its own user, and never touches the audio pipeline.

## What it gives

- Capability `mic.listen`, requiring `api1` and `mic1` in the catalog. Every device family (the Dots
  too: they have microphones).
- Consent line, drawn **bold** as `voice.transcripts` is, in every screen language: **Hears the
  room through this device's microphones, all the time, as audio: anything said or played near it
  reaches this add-on's code.**
- The audio: the same 16 kHz mono stream TECHO5 sends to wake word detection (after its own echo
  cancellation and leveling, or the External ASP's output when that is active), as signed 16-bit
  little-endian samples in 20 ms frames (320 samples). Delivered over a Unix socket of the add-on's own,
  `mic.sock` beside its API socket (as `files.sock` and `audio.sock` are), readable only by the
  add-on's user.
- Each frame is preceded by a small header: a sequence number (gaps show dropped frames), a flag
  set while this device's speaker is playing (so an add-on can ignore its own media without a
  reference channel), and a flag set during a voice turn.
- `mic.start` / `mic.stop` ops: audio flows only between them, so an add-on that pauses (a quiet room
  gate, a schedule) costs nothing. `mic.status` answers whether it flows and why not.
- `mic.state` event: `{"flowing": bool, "reason": "..."}`, `reason` one of `started`, `stopped`,
  `muted`.

## The privacy boundary

- **Muted means nothing.** While the microphones are muted (the button, Home Assistant's switch, or
  the hardware switch where the device has one), no frames are sent at all, not zeroed frames, and
  `mic.state` says `muted`. The SoftwareCut boundary applies as it does to everything else downstream.
- **Never a conversation.** During a phone call, Drop In, intercom or a talk through a camera, from
  its first ring to its end, no frames are sent either.
- **The owner can see it.** While any add-on receives audio, the listening mark is shown everywhere
  room audio flows (Shows and Spot) — in the device pill (including over the settings sheet) and
  dimmed in the night clock's own red on the red night clock so it does not light a dark bedroom —
  and a Home Assistant binary sensor *Add-on listening* is on (every device, the Dots included). Its
  companion text sensor names the add-ons.
- **Never stored by TECHO5.** The device keeps nothing of what it sends; the frames go out of a ring of
  a few frames and are dropped if the add-on is slow (it never backs up the audio pipeline or delays
  wake word detection).
- **Catalog review rule** (in docs/addon-api.md and the listing guide): a version with `mic.listen` is
  listed only if it analyzes the audio on the device and sends results, not audio. One exception
  (owner, 2026-12-08): short clips of what set off an alert (at most a few seconds each, kept in
  memory only) may be played back on the local network, never sent to the internet, and only once
  the owner has turned that on in the add-on (off by default). Continuous or on-demand streaming of
  the room is never listed. Nothing is kept on flash except what the owner explicitly asks it to
  save. Its README says what it detects, what it sends and whether it keeps alert clips.
- Revoking the grant, removing the add-on or stopping it closes `mic.sock` at once.

## Costs

- CPU: a copy of each 20 ms frame to one socket per listening add-on; nothing when none listens.
- Memory: a ring of 16 frames (10 KB) per listening add-on.
- eMMC: none (about 0 MB/day added); the setting is the grant, kept with the add-on's other grants.

## Not in mic1

- Raw multichannel microphone audio or the playback reference (that stays the External ASP's role,
  for audio processing helpers that run as root by hand).
- Audio while muted, ever.
- Playing audio (that is `media` and `sound`).

## Order of work

1. pkg/addonapi wire types and client (`mic.start`, `mic.stop`, `mic.status`, `mic.state`, the frame
   header), serve ops, catalog (`mic1`, bold consent line), addonhost (the socket, the tap, the ring),
   the listening mark and the Home Assistant sensor, the fake device (`-mic file.wav` plays a WAV into
   an add-on's `mic.sock`), docs/addon-api.md "Room audio (mic1)" section.
2. Tests: the mute boundary (no frames while muted, flowing again after), slow reader drops instead of
   blocking, frame format, socket permissions, capability gate, consent line in every language.
3. Reach out to calin2k (addons#2) once it is in a release.

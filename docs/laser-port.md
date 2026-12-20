# TECHO5 on the Echo 4th gen (laser)

Notes on bringing up TECHO5's full-Linux userspace, and the `echod` voice-satellite
daemon, on the 4th generation Amazon Echo — the sphere, codename `laser`, a MediaTek
MT8512 board. This is a work-in-progress port; this page records what works, how the
hardware was characterised, and what is still open.

All firmware blobs, kernel modules, and acoustic tuning that belong to Amazon are
**adopted at runtime from the device's own stock partition** and are never shipped
in this repo. Nothing here depends on redistributing them.

## Layout

`laser` is an A/B-slot board. Fire OS lives on `system_a` (`/dev/mmcblk0p13`); TECHO5
installs its Linux root filesystem on `system_b` (`/dev/mmcblk0p14`), mounted read-write.
The board brings its own OpenRC services up from that root after the kernel hands over.

## What works

- **Networking** — USB-RNDIS gadget (a fallback path over the USB-C port) and Wi-Fi
  (the MT7663, WPA2), with SSH (dropbear) for access.
- **Audio** — the `mtsndcard` sound card: speaker playback (all three drivers, see
  below) and the raw 6-microphone array.
- **echod** — runs as an ESPHome-native Home Assistant voice satellite: it is
  discovered over mDNS, pairs with Home Assistant, exposes its entities, and streams
  the microphone array through its capture path.

## Audio bring-up

The audio subsystem is the interesting part of this board. See
[`tools/linux/laser/techo5-audio.sh`](../tools/linux/laser/techo5-audio.sh) for the
script that implements all of this.

### The DSP firmware load

The ASoC machine driver needs a DSP front-end DAI (`FE_HOSTLESS_VA`) that is only
registered by the `mt8512-adf-pcm` component once the audio DSP is running. The DSP is
booted from a firmware blob by a *built-in* driver whose `request_firmware` is a
one-shot initcall very early in boot. On a stock boot the firmware is reachable by
then; on this port the root filesystem is not mounted that early, so the request fails
and the card never registers (`snd_soc_register_card -517`, "FE_HOSTLESS_VA not
registered").

The fix is to re-trigger the firmware load after the root filesystem is up, by reading
the driver's `reload` sysfs node.

### The clock-power-on boot race

There is a second failure that bites even once the blob is reachable. The first reload
at ~5 s of boot races the ADSP clock and fails, on both warm and cold boot:

```
[ADSP] adsp_clock_power_on fail!
mt8512_dsp_fw_reload: Load DSP FW fail: -17
```

Re-triggering the reload clears it after a try or two, once the clock is up:

```
[ADSP] HIFIxDSP start to run now.
DSP FW Load Complete
```

Each re-read of the `reload` node also **stops** any half-started DSP, so the bring-up
script retries the trigger in a loop, waits for a *fresh* run marker each time (it
counts markers so a stale one from an earlier attempt does not fool it), and stops the
moment the card registers — re-triggering a running DSP would knock it back down.

### Binding the mics and the front end

Once the DSP runs, two more binds are needed:

- the microphone ADCs sit on the DSP's own I2C controller (`i2c-ipi`), so they only
  answer after the DSP is up — the script binds that controller then;
- the `adsp_pcm` platform device is bound to `mt8512-adf-pcm`, which registers the
  front-end DAI and lets the card finish registering.

The script then creates the `/dev/snd/*` nodes by hand (there is no udev/mdev hotplug
in this minimal userspace).

## Microphones

Six microphones, as two TI TLV320ADC5140 codecs (codec A and codec B, three mics each)
sharing one eTDM1 input as an 8-slot TDM frame at 96 kHz / 32-bit. A static DAPM route
taps that frame to a capture device, so:

```
arecord -D hw:0,8 -f S32_LE -c 8 -r 96000
```

reads the array directly. Two things are essential:

- **capture the full 8-slot frame (`-c 8`)**. The frame is fixed at eight slots; asking
  for six misaligns the DMA and the capture fills with alternating full-scale garbage.
  Slots 0–5 are the six mics; slots 6/7 are an aux line-in pair.
- at boot, two aux "Ch4" slot offsets both default to slot 3, colliding with a real
  mic on slot 3 (three TDM drivers on one slot → a stuck, hot, full-scale channel). The
  fix is to park those two aux channels on the otherwise-unused slots 6/7; then all six
  mics are clean.

### Measured geometry

The device's acoustic config names a 65 mm planar ring but does not give the real
per-mic angular layout for this unit (its coordinate block is a generic ring template).
The actual layout was measured, by playing a point-source stimulus and rotating the
unit through a full turn while capturing the array, then reading each mic's
loudness-envelope phase as its azimuth (immune to per-mic sensitivity differences;
time-of-arrival correlation is unusable here because the sphere shadows the far mics).

The result: the six mics are **two arcs of three, about 180° apart, grouped by codec** —
codec A's three mics span a ~40° arc, codec B's three the opposite arc — on a 65 mm
planar ring, centroid dead-centre. The absolute rotation offset and chirality are
provisional until the LED ring is mapped; the relative shape is good to about ±10°.

## Speaker

Three drivers on **two** TI TAS5805M amplifiers across one four-channel eTDM2 output
(the device tree forces it to 4 channels / 96 kHz / 32-bit, two codecs):

- **amplifier A** (interconnect `O04`/`O05`) drives the two **tweeters**;
- **amplifier B** (`O06`/`O07`) drives the **woofer**.

This was confirmed by measuring each amplifier's acoustic output with the mic array:
amp B is ~13 dB stronger at 40–150 Hz and rolls off above ~500 Hz (a textbook woofer),
amp A the opposite (tweeters). The two cross over near 350 Hz.

All four output slots are fed by the multichannel downlink front end (DLM, playback
device 0), routed `O04 I22 / O05 I23 / O06 I24 / O07 I25`, with the amp power rail
(`Speaker_Power_Enable`) on. A stereo-only downlink (DL2) reaches only `O04`/`O05`, so
a naive stereo path drives only the tweeters and the woofer stays silent — which was the
original symptom.

### How echod drives it

echod mixes in stereo internally, and that assumption runs through the whole playback
pipeline, so rather than widen it everywhere, the `laser` speaker path opens the
four-channel DLM front end and expands each stereo period into the four-channel frame
right before the write, splitting it with a 4th-order Linkwitz-Riley crossover at
350 Hz: high-passed left/right to the tweeters, low-passed mono sum to the woofer. Every
other board keeps the identity (stereo) path. See
`echod/internal/hardware/speaker/output_laser.go` and `paths_laser.go`.

Verified on the unit: a 20 Hz–16 kHz sweep played through echod's real player path now
shows strong 80–350 Hz in the mic capture (~−4 dB, versus ~−86 dB when only the tweeters
were driven).

## Persistence

Two OpenRC services, in the `default` runlevel
([`tools/linux/laser/`](../tools/linux/laser/)):

- `techo5-audio` runs the bring-up script above once at boot;
- `echod` runs the daemon under `supervise-daemon` (auto-respawn on crash), after the
  sound card and network are up.

## Still open

- **Wake word** — no local wake word yet. Options are adopting the stock vendor
  wake-word engine and models from the device's own Fire OS partition, or the
  microWakeWord models echod already supports.
- **Speaker EQ** — playback is flat; the vendor driver-EQ config has not been adopted,
  so echod logs "playing untuned". The crossover frequency (350 Hz) is an estimate from
  the measured driver responses and is easy to retune.
- **LED ring** — not yet driven; mapping it will also pin the microphone geometry's
  absolute rotation and chirality.
- **3.5 mm jack** — the 4th gen has an audio output jack; how it is routed on this card
  has not been read yet.

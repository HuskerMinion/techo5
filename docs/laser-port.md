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
- **Audio** — the `mtsndcard` sound card: speaker playback through the full three-driver
  vendor tuning (see below) and the raw 6-microphone array.
- **echod** — runs as an ESPHome-native Home Assistant voice satellite: it is
  discovered over mDNS, pairs with Home Assistant, exposes its entities, and streams
  the microphone array through its capture path.
- **Wake word** — local, on-device ("Okay Nabu", microWakeWord), verified end to end
  into Home Assistant Assist.
- **Speaker EQ** — the vendor's own three-driver tuning (crossover, per-driver EQ and the
  limiters that protect the woofer), adopted from the device at runtime.
- **LED ring** — the 24-LED ring (two LP5036 drivers) under echod's control, as a Home
  Assistant light.
- **Motion** — presence detection by ultrasound (a 28–40 kHz tone out the tweeters,
  Doppler on the mics), exposed as a Home Assistant Motion sensor.
- **Light** — the ambient light sensor (TSL2572) streamed to Home Assistant as lux.
- **Cold boot** — the whole stack comes up unattended from a true power-loss boot in
  ~90 s (see Persistence).
- **Thread (radio)** — the Qorvo GP712 802.15.4 radio is up on Linux; the border router
  is still a work in progress (see below).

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
before the upsampler. The expansion runs the speaker through the vendor's own
three-driver tuning (`echod/internal/lib/asp/laser.go`, driven from `output_laser.go`): a
volume-dependent EQ, a per-driver crossover (Linkwitz-Riley near 1600 Hz — tweeters
high-passed, woofer low-passed), per-driver driver-EQ, and two limiter groups (the
tweeters linked, the woofer on its own) that hold the woofer off its excursion under the
EQ's bass lift — the same chain Fire OS runs. Its config files are Amazon's and are
adopted from the device at runtime (`/vendor/etc/audio-algorithms`); if they are absent
the path falls back to a plain 350 Hz crossover so the woofer still plays, untuned. Every
other board keeps the identity (stereo) path.

The ultrasound presence tone (below) is mixed in after the tuning and its limiters, above
the upsampler, across all four card lanes — the tweeters carry it, the woofer cannot.

Verified on the unit: a 20 Hz–16 kHz sweep plays clean through the real player path with
no clipping (the limiter holds), both driver bands radiate, and it was signed off by ear.

## Wake word

Wake-word detection runs on-device with the open microWakeWord engine echod already
carries; the default model is "Okay Nabu". The model lives under echod's state directory
and is advertised to Home Assistant, which streams the utterance to Assist on a hit.
(Amazon's own Pryon wake engine is not used.)

## LED ring

A 24-LED ring driven by two LP5036 chips (`/sys/class/leds/lp5036:ledmod_0..23`). echod's
board-agnostic class-ring driver counts the modules and drives all 24; the ring is
exposed to Home Assistant as a light. Index 0 sits at the back over the power socket and
the modules run clockwise, which matches echod's ring convention, so no remapping is
needed.

## Motion & light sensors

- **Motion** — the 4th gen has no PIR; it senses presence by ultrasound. echod emits a
  28–40 kHz tone out the tweeters and watches the microphone array for the Doppler
  sidebands a moving person adds. It is off by default and turned on from Home Assistant,
  where it appears as a Motion binary sensor with a sensitivity control.
- **Light** — the ambient sensor is a TSL2572 (I2C, an IIO device). echod reads its lux
  and streams it to Home Assistant as a light sensor. (There is also a TMP112 board
  temperature sensor on the same bus, not yet used.)

## Thread / 802.15.4 (work in progress)

The radio is a Qorvo GP712 (with a QPF4230A front-end and Wi-Fi coexistence) on SPI
(`/spi@1100a000/spi@0`, `qorvo,gp712`). It is not a mainline Linux `ieee802154` device:
Qorvo's driver is a host-MAC split across four out-of-tree GPL modules
(`gp712_{osal,osaloem,regaccess,mac}`). Because TECHO5 runs on the board's own kernel,
those modules load directly (as the DSP HAL does) — `tools/linux/laser/techo5-thread.sh`
adopts them from the stock partition, loads them, and creates the `/dev/gp` char nodes.
**The radio is up and persisted**: it reports its firmware version and the node appears
every boot.

The border router is the open piece. The stack is a standard OpenThread RCP:
`otbr-agent` ↔ Spinel ↔ `ot-rcp` ↔ GP712. Both `otbr-agent` (with the REST API for Home
Assistant) and `ot-rcp` build cleanly from the public OpenThread / Qorvo sources
(cross-compiled, static). The open problem is the RCP handshake: Qorvo's userspace lib is
version-locked to its kernel driver, so the stock partition's `ot-rcp` (matched to the
loaded driver) is the one that drives this chip — and getting that `ot-rcp` and a mainline
`otbr-agent` to complete the Spinel handshake on this userspace is not solved yet. Zigbee
is out of scope by choice; Matter-over-Thread would follow the border router.

## Persistence

OpenRC services in the `default` runlevel
([`tools/linux/laser/`](../tools/linux/laser/)):

- `techo5-audio` runs the audio bring-up script above once at boot (and adopts the DSP
  firmware/HAL and the vendor speaker tuning from the stock partition if they are not
  already in place);
- `techo5-thread` loads the GP712 radio and creates its nodes;
- `echod` runs the daemon under `supervise-daemon` (auto-respawn on crash), after the
  sound card and network are up.

The audio bring-up races the ADSP clock, which is not ready until ~70 s of boot, so the
script retries the firmware load on a fast cadence until the card registers and then, if
echod has already started without a card, restarts it so it attaches. A true power-loss
cold boot was validated: the whole stack — Wi-Fi, Home Assistant link, audio (with the
late card), speaker EQ, wake word, motion and light — comes back unattended in ~90 s.

## Still open

- **Thread border router** — the GP712 radio is up; the `otbr-agent`↔`ot-rcp` Spinel
  handshake is the remaining work (see above).
- **3.5 mm jack** — the 4th gen has an audio output jack; how it is routed on this card
  has not been read yet.
- **Zigbee / Matter** — Zigbee is out of scope by choice; Matter-over-Thread would
  follow a working border router.

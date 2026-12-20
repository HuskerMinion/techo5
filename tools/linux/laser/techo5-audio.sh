#!/bin/sh
# techo5-audio.sh - bring up the laser sound card (TAS5805M speaker amps + 6-mic
# TLV320ADC5140 array, via the MT8512 AFE and the audio DSP) on the Alpine system.
#
# Why this is needed on our boot:
#   The laser ASoC machine driver (mt8512-laser) needs the DSP front-end DAI
#   FE_HOSTLESS_VA, which is registered by the mt8512-adf-pcm component once the
#   audio DSP is running. The DSP is booted from dsp_firmware.bin by a *built-in*
#   driver whose firmware request is a one-shot initcall at ~0.5s of boot. On a
#   Fire OS boot the system partition is already the root then, so the blob is
#   found; on our boot we are still in the bring-up ramdisk at that point, the
#   request fails (-ENOENT), the DSP never runs, adf-pcm defers forever, and the
#   card never registers (snd_soc_register_card -517, "FE_HOSTLESS_VA not
#   registered"). The mic ADCs sit on the DSP's own I2C bus (i2c-ipi), so they
#   only answer once the DSP is up, too.
#
#   There is a *second* failure that bites even after the blob is reachable: the
#   first reload at ~5s races the ADSP clock and fails with
#     [ADSP] adsp_clock_power_on fail! / mt8512_dsp_fw_reload: Load DSP FW fail: -17
#   on both warm and cold boot. Re-triggering the reload (reading the reload node
#   again, which also stops any half-started DSP) clears it after a try or two,
#   once the clock is up: "[ADSP] HIFIxDSP start to run now / DSP FW Load Complete".
#
# What we do, after switch_root (rootfs now present):
#   1. Adopt dsp_firmware.bin + the DSP HAL modules from Fire OS system_a (the
#      blobs are Amazon's and are never shipped in this repo).
#   2. Load dsp_hal.ko (+ mt8512-dsp-hal-pcm.ko, to match Fire OS).
#   3. Re-trigger the DSP firmware load, retrying until it actually runs; then
#      bind the ADC i2c bus (i2c-ipi) and the adf-pcm FE, and let the card
#      register. We retry the whole trigger until "mtsndcard" appears and STOP the
#      moment it does -- re-reading the reload node under a running DSP knocks it
#      back down.
#   4. Create the /dev/snd/* nodes (no udev/mdev hotplug running) and set a sane
#      default route (DLM -> ETDM2-out -> the two TAS5805M amps) + amp volume, so a
#      bare aplay works; echod sets its own route (incl. the woofer crossover) when
#      it opens the stream.
KREL=$(uname -r)
MODDIR=/lib/modules/$KREL
FWDIR=/lib/firmware
SYSA=/dev/mmcblk0p13
FWLOAD=/sys/devices/platform/dsp_fw_load/reload
ADFDRV=/sys/bus/platform/drivers/mt8512-adf-pcm
ADCI2C=/sys/bus/platform/drivers/adsp-i2c

log() { echo "techo5-audio: $*" > /dev/kmsg 2>/dev/null; echo "techo5-audio: $*"; }

# Already up? (idempotent / re-run safe)
if grep -q 'mtsndcard' /proc/asound/cards 2>/dev/null && [ -c /dev/snd/pcmC0D0p ]; then
	log "sound card already up"
	exit 0
fi

# 1. Adopt DSP firmware + HAL modules from system_a if not already present.
if [ ! -f "$FWDIR/dsp_firmware.bin" ] || [ ! -f "$MODDIR/dsp_hal.ko" ]; then
	log "adopting DSP firmware + HAL modules from system_a"
	mkdir -p /mnt/sysa "$MODDIR" "$FWDIR" /vendor/firmware
	mount -t ext4 -o ro "$SYSA" /mnt/sysa 2>/dev/null || mount -o ro "$SYSA" /mnt/sysa
	cp -f /mnt/sysa/system/vendor/firmware/dsp_firmware.bin "$FWDIR/" 2>/dev/null || true
	cp -f "$FWDIR/dsp_firmware.bin" /vendor/firmware/ 2>/dev/null || true
	for m in dsp_hal.ko mt8512-dsp-hal-pcm.ko; do
		cp -f "/mnt/sysa/system/lib/modules/$m" "$MODDIR/" 2>/dev/null || true
	done
	umount /mnt/sysa 2>/dev/null || true
fi

# 2. Load the DSP HAL (provides the IPC the adf-pcm component uses to talk to the DSP).
if ! grep -q '^dsp_hal ' /proc/modules 2>/dev/null; then
	insmod "$MODDIR/dsp_hal.ko" 2>/dev/null || { log "dsp_hal load failed"; exit 0; }
fi
if ! grep -q '^mt8512_dsp_hal_pcm ' /proc/modules 2>/dev/null; then
	insmod "$MODDIR/mt8512-dsp-hal-pcm.ko" 2>/dev/null || true
fi

# 3. Boot the audio DSP (retrying past the clock-power-on race) and register the card.
runs() { dmesg 2>/dev/null | grep -c 'HIFIxDSP start to run now'; }

bind_and_card() {
	# Mics (TLV320ADC5140 x2) hang off the DSP's own I2C controller; they only
	# answer once the DSP runs, so bind i2c-ipi now.
	if [ -d "$ADCI2C" ] && [ ! -e "$ADCI2C/i2c-ipi" ]; then
		echo i2c-ipi > "$ADCI2C/bind" 2>/dev/null || true
	fi
	# adf-pcm registers FE_HOSTLESS_VA, which lets the card finish registering.
	if [ -d "$ADFDRV" ] && [ ! -e "$ADFDRV/adsp_pcm" ]; then
		echo adsp_pcm > "$ADFDRV/bind" 2>/dev/null || true
	fi
	i=0; while [ $i -lt 10 ]; do
		grep -q 'mtsndcard' /proc/asound/cards 2>/dev/null && return 0
		sleep 1; i=$((i + 1))
	done
	return 1
}

if [ -r "$FWLOAD" ]; then
	attempt=0
	while [ $attempt -lt 8 ]; do
		grep -q 'mtsndcard' /proc/asound/cards 2>/dev/null && break
		log "booting audio DSP (attempt $((attempt + 1)))"
		before=$(runs)
		cat "$FWLOAD" > /dev/null 2>&1 || true
		# Wait for a *fresh* run marker from this trigger (count, so a stale marker
		# from an earlier attempt does not fool us) before binding.
		j=0; while [ $j -lt 12 ]; do
			[ "$(runs)" -gt "$before" ] && break
			sleep 1; j=$((j + 1))
		done
		bind_and_card && break
		attempt=$((attempt + 1))
	done
else
	log "warning: $FWLOAD not present"
fi

if ! grep -q 'mtsndcard' /proc/asound/cards 2>/dev/null; then
	log "sound card did not register"
	exit 0
fi

# 4. Create /dev/snd nodes (no udev/mdev running).
mkdir -p /dev/snd
for s in /sys/class/sound/*/dev; do
	[ -f "$s" ] || continue
	d=$(dirname "$s"); name=${d##*/}
	case "$name" in
	pcmC*|controlC*|hwC*)
		mm=$(cat "$s"); maj=${mm%%:*}; min=${mm##*:}
		[ -e "/dev/snd/$name" ] || mknod "/dev/snd/$name" c "$maj" "$min"
		;;
	esac
done

# Default speaker route for a bare aplay: the multichannel downlink DLM (hw:0,0)
# -> interconnect I22/I23/I24/I25 -> ETDM2-out -> the two TAS5805M amps (A = the two
# tweeters on O04/O05, B = the woofer on O06/O07), with the amp power rail on.
# echod reapplies this and adds the woofer crossover when it opens the stream.
amixer -c0 sset "Master TAS5805m Playback Volume A" 90 >/dev/null 2>&1 || true
amixer -c0 sset "Master TAS5805m Playback Volume B" 90 >/dev/null 2>&1 || true
amixer -c0 sset "Speaker_Power_Enable" on >/dev/null 2>&1 || true
amixer -c0 sset "O04 I22" on >/dev/null 2>&1 || true
amixer -c0 sset "O05 I23" on >/dev/null 2>&1 || true
amixer -c0 sset "O06 I24" on >/dev/null 2>&1 || true
amixer -c0 sset "O07 I25" on >/dev/null 2>&1 || true

# Mic array (TLV320ADC5140 x2 on the DSP's i2c-ipi bus). The ADCs stream onto the
# ETDM1-in TDM once reset is DE-asserted (the "ADC Reset" control asserts reset at 1
# and releases it at 0 -- the opposite of what Fire OS's mixer_paths default suggests).
# Raw capture: the codec feeds a *static* DAPM route "ETDM1 Capture -> UL8", so
#   arecord -D hw:0,8 -f S32_LE -c 8 -r 96000
# taps the 8-slot frame directly (slots 0-5 = the six mics). ETDM1-in is fixed at
# 96 kHz / 8ch / 32-bit (DSP_A) in the DT, so the capture MUST be -c 8 -r 96000
# -f S32_LE or the memif read is rate/frame-misaligned and full of full-scale
# glitches. echod sets the per-mic slot offsets (parking the two aux channels off the
# mic slots to clear the slot-3 collision) when it opens capture.
amixer -c0 sset "ADC Reset A" 0 >/dev/null 2>&1 || true
amixer -c0 sset "ADC Reset B" 0 >/dev/null 2>&1 || true
for c in 1 2 3; do
	amixer -c0 sset "Ch$c Gain A" 20 >/dev/null 2>&1 || true
	amixer -c0 sset "Ch$c Gain B" 20 >/dev/null 2>&1 || true
	amixer -c0 sset "Ch$c Digital Capture Vol A" 201 >/dev/null 2>&1 || true
	amixer -c0 sset "Ch$c Digital Capture Vol B" 201 >/dev/null 2>&1 || true
done

log "sound card up: $(sed -n 's/^ *0 \[\([^ ]*\).*/\1/p' /proc/asound/cards) (aplay -D hw:0,0 speaker / arecord -D hw:0,8 -f S32_LE -c8 -r96000 mics)"
exit 0

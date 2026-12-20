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
#   ADSP clock is not ready for a long time into our boot, so every reload until
#   then fails with
#     [ADSP] adsp_clock_power_on fail! / mt8512_dsp_fw_reload: Load DSP FW fail: -17
#   Measured on a USB-powered power-key boot: the clock first powers on only at
#   ~70s of uptime; reloads before that all fail. So we must retry the reload
#   *past* that, quickly, until one finally runs ("HIFIxDSP start to run now").
#
# What we do, after switch_root (rootfs now present):
#   1. Adopt dsp_firmware.bin + the DSP HAL modules from Fire OS system_a (the
#      blobs are Amazon's and are never shipped in this repo).
#   2. Load dsp_hal.ko (+ mt8512-dsp-hal-pcm.ko, to match Fire OS).
#   3. Re-trigger the DSP firmware load, retrying *fast* until it actually runs
#      (the ADSP clock can take ~70s of uptime to power on); then bind the ADC
#      i2c bus (i2c-ipi) and the adf-pcm FE, and let the card register. We stop
#      re-reading the reload node the moment the card appears -- re-reading it
#      under a running DSP knocks it back down.
#   4. Create the /dev/snd/* nodes (no udev/mdev hotplug running) and set a sane
#      default route (DLM -> ETDM2-out -> the two TAS5805M amps) + amp volume.
#   5. If echod is already running (it starts early, before the card exists,
#      because this service backgrounds), restart it so it attaches to the card
#      that just came up. Otherwise it would sit cardless until the next restart.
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

# 1b. Adopt the speaker tuning (the vendor's three-driver DSP EQ: Volume EQ, per-driver driver EQ by
#     speaker vendor, crossover and the limiter config in AFE.cfg) from system_a if it is not already
#     on the vendor path, so echod's lib/asp LaserTuning plays the tuned output rather than its plain
#     crossover fallback. /vendor is on the persistent rootfs, so this normally runs only once; it
#     self-heals a wiped copy. These files are Amazon's and are never shipped in the repo.
AADIR=/vendor/etc/audio-algorithms
if [ ! -f "$AADIR/AFE.cfg" ]; then
	log "adopting speaker tuning from system_a"
	mkdir -p "$AADIR" /mnt/sysa
	mount -t ext4 -o ro "$SYSA" /mnt/sysa 2>/dev/null || mount -o ro "$SYSA" /mnt/sysa 2>/dev/null
	SAA=/mnt/sysa/system/vendor/etc/audio-algorithms
	for f in AFE.cfg UserEQ.cfg \
		VolEQ_10.cfg VolEQ_20.cfg VolEQ_30.cfg VolEQ_40.cfg VolEQ_50.cfg \
		VolEQ_60.cfg VolEQ_70.cfg VolEQ_80.cfg VolEQ_90.cfg VolEQ_100.cfg \
		DEQ_Left.cfg DEQ_Right.cfg DEQ_Woofer.cfg \
		GGEC_DEQ_Left.cfg GGEC_DEQ_Right.cfg GGEC_DEQ_Woofer.cfg \
		Crossover_Singleton_Left.cfg Crossover_Singleton_Right.cfg Crossover_Singleton_Woofer.cfg; do
		cp -f "$SAA/$f" "$AADIR/" 2>/dev/null || true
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

# 3. Boot the audio DSP (retrying fast, past the long clock-power-on wait) and
#    register the card.
runs() { dmesg 2>/dev/null | grep -c 'HIFIxDSP start to run now'; }

card_up() { grep -q 'mtsndcard' /proc/asound/cards 2>/dev/null; }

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
	i=0; while [ $i -lt 5 ]; do
		card_up && return 0
		sleep 1; i=$((i + 1))
	done
	return 1
}

if [ -r "$FWLOAD" ]; then
	# Retry fast (every ~2s) for up to ~200s: the ADSP clock can take ~70s of
	# uptime to power on, and we want to catch the first moment it does rather
	# than up to a slow attempt-interval later.
	attempt=0
	while [ $attempt -lt 100 ]; do
		card_up && break
		attempt=$((attempt + 1))
		[ $((attempt % 5)) -eq 1 ] && log "booting audio DSP (try $attempt, up $(cut -d. -f1 /proc/uptime)s)"
		before=$(runs)
		cat "$FWLOAD" > /dev/null 2>&1 || true
		# Did this trigger actually start the DSP? (a fresh run marker)
		j=0; ok=0
		while [ $j -lt 3 ]; do
			if [ "$(runs)" -gt "$before" ]; then ok=1; break; fi
			sleep 1; j=$((j + 1))
		done
		if [ $ok -eq 1 ]; then
			bind_and_card && break
		else
			# Clock still not up: short pause, then try again.
			sleep 2
		fi
	done
else
	log "warning: $FWLOAD not present"
fi

if ! card_up; then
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
amixer -c0 sset "ADC Reset A" 0 >/dev/null 2>&1 || true
amixer -c0 sset "ADC Reset B" 0 >/dev/null 2>&1 || true
for c in 1 2 3; do
	amixer -c0 sset "Ch$c Gain A" 20 >/dev/null 2>&1 || true
	amixer -c0 sset "Ch$c Gain B" 20 >/dev/null 2>&1 || true
	amixer -c0 sset "Ch$c Digital Capture Vol A" 201 >/dev/null 2>&1 || true
	amixer -c0 sset "Ch$c Digital Capture Vol B" 201 >/dev/null 2>&1 || true
done

log "sound card up at $(cut -d. -f1 /proc/uptime)s: $(sed -n 's/^ *0 \[\([^ ]*\).*/\1/p' /proc/asound/cards)"

# 5. echod starts early (before the card exists, because this service backgrounds),
#    so it comes up with no speaker/mic. Now that the card is here, restart it so it
#    attaches -- but only if it is already running (don't race its own startup).
if rc-service echod status >/dev/null 2>&1 && pgrep -f '/usr/local/sbin/echod run' >/dev/null 2>&1; then
	log "restarting echod so it attaches to the card"
	rc-service echod restart >/dev/null 2>&1 || true
fi
exit 0

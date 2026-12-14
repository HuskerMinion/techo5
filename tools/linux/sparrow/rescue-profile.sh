# Sourced by /etc/profile on the sparrow store root: the rescue environment's login shells (SSH over
# Wi-Fi). See tools/linux/rescue-profile.sh for why this is not /etc/motd.

cat <<'EOT'

  TECHO5 rescue environment (Lenovo Smart Clock)
  ----------------------------------------------
  No slot was started this boot, so you are on the root of system_a
  (the slot store), read-only. Nothing has been erased.

    STORE=/ slotctl status          what the slots hold and why none booted
    STORE=/ slotctl switch a        boot slot a next (a bad slot goes back on trial)
    STORE=/ slotctl install <rootfs.tar.gz>   a rootfs into the other slot, on trial
    cat /data/techo5-linux/rescue.log   what this boot did
    cat /data/techo5-linux/init.log     what /init did, every boot
    vi /data/techo5-linux/wpa_supplicant.conf   add a Wi-Fi network
    reboot -f                       a plain `reboot` does nothing here: PID 1 is a script

  The way back below all of this: hold Vol+ while plugging in power
  (USB cable to the computer first) for fastboot.

EOT

PS1='techo5-rescue:\w # '
export PS1

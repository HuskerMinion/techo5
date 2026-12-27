# Sourced by /etc/profile on the amber store root: the rescue environment's login shells (SSH over
# Wi-Fi). See tools/linux/rescue-profile.sh for why this is not /etc/motd.

cat <<'EOT'

  TECHO5 rescue environment (Lenovo Smart Display 8)
  --------------------------------------------------
  No slot was started this boot, so you are on the root of system_a
  (the slot store), read-only. Nothing has been erased.

    STORE=/ slotctl status          what the slots hold and why none booted
    STORE=/ slotctl switch a        boot slot a next (a bad slot goes back on trial)
    STORE=/ slotctl install <rootfs.tar.gz>   a rootfs into the other slot, on trial
    cat /data/techo5-linux/rescue.log   what this boot did
    cat /data/techo5-linux/init.log     what /init did, every boot
    vi /data/techo5-linux/wpa_supplicant.conf   add a Wi-Fi network
    reboot                          (or poweroff) when you are done

  The way back below all of this: unplug power, hold volume down and
  plug it back in (USB cable to the computer) for fastboot.

EOT

PS1='techo5-rescue:\w # '
export PS1

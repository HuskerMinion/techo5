# laser (Echo 4th gen) Linux bring-up

Boot-time glue for running TECHO5's full-Linux (Alpine) userspace on the 4th gen
Amazon Echo (sphere, codename `laser`, MT8512). These files live on the device's
root filesystem slot; they are not built into echod. See
[`docs/laser-port.md`](../../../docs/laser-port.md) for the hardware notes behind them.

| file               | installs as                 | what it does |
|--------------------|-----------------------------|--------------|
| `techo5-audio.sh`  | `/usr/local/sbin/techo5-audio.sh` | Brings up the `mtsndcard` sound card: adopts the DSP firmware + HAL modules (and the vendor speaker tuning) from the unit's own Fire OS partition, boots the audio DSP (retrying fast past the clock-power-on boot race until the card registers, then restarting `echod` so it attaches), binds the mic I2C bus and the adf-pcm front end, creates the `/dev/snd/*` nodes, and sets a default speaker route. |
| `techo5-thread.sh` | `/usr/local/sbin/techo5-thread.sh` | Brings up the Qorvo GP712 802.15.4 (Thread) radio: adopts the GP712 host-MAC kernel modules from the stock partition, loads them, and creates their `/dev/gp*` char nodes (majors read from `/proc/devices`, not hardcoded). Idempotent. The radio itself works; the OpenThread border router on top is still a work in progress — see [`docs/laser-port.md`](../../../docs/laser-port.md). |
| `echod`            | `/etc/init.d/echod`         | OpenRC service that runs `echod` under `supervise-daemon`, after the sound card and network are up. |
| `techo5-thread`    | `/etc/init.d/techo5-thread` | OpenRC service that runs `techo5-thread.sh` once at boot. |

A matching OpenRC service for `techo5-audio.sh` (`/etc/init.d/techo5-audio`) runs
the script once at boot in the `default` runlevel.

Nothing here contains device secrets or Amazon firmware. The DSP firmware blob
(`dsp_firmware.bin`), the DSP HAL kernel modules, Amazon's acoustic tuning, and the
Qorvo GP712 kernel modules are Amazon's / Qorvo's and are **adopted at runtime from the
device's own stock partition** — they are never redistributed in this repo.

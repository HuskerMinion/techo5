# laser (Echo 4th gen) Linux bring-up

Boot-time glue for running TECHO5's full-Linux (Alpine) userspace on the 4th gen
Amazon Echo (sphere, codename `laser`, MT8512). These files live on the device's
root filesystem slot; they are not built into echod. See
[`docs/laser-port.md`](../../../docs/laser-port.md) for the hardware notes behind them.

| file               | installs as                 | what it does |
|--------------------|-----------------------------|--------------|
| `techo5-audio.sh`  | `/usr/local/sbin/techo5-audio.sh` | Brings up the `mtsndcard` sound card: adopts the DSP firmware + HAL modules from the unit's own Fire OS partition, boots the audio DSP (retrying past the clock-power-on boot race), binds the mic I2C bus and the adf-pcm front end, creates the `/dev/snd/*` nodes, and sets a default speaker route. |
| `echod`            | `/etc/init.d/echod`         | OpenRC service that runs `echod` under `supervise-daemon`, after the sound card and network are up. |

A matching OpenRC service for `techo5-audio.sh` (`/etc/init.d/techo5-audio`) runs
the script once at boot in the `default` runlevel.

Nothing here contains device secrets or Amazon firmware. The DSP firmware blob
(`dsp_firmware.bin`), the DSP HAL kernel modules, and Amazon's acoustic tuning are
Amazon's and are **adopted at runtime from the device's own stock partition** — they
are never redistributed in this repo.

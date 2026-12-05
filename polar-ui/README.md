# Polar UI

A web interface for the screen, rendered on the device itself: `dashcast` runs a headless Chromium
and sends the picture to the screen in place of the clock.

It needs an Echo Show with a 64-bit kernel (tried on an Echo Show 8, 1st gen). Chromium is only
packaged by Alpine for 64-bit ARM, so it lives in its own 64-bit root under `/data`, which updates
leave alone.

## Files

- `www/`: the interface, plain HTML, CSS and JavaScript with no build step. It reloads itself when a file
  on the device changes.
- `www/js/bridge.js`: what the page knows about the device. For now it is simulated.
- `start.sh`: mounts what the 64-bit root needs and starts `dashcast` in it.

## On the device

1. A 64-bit Alpine root at `/data/apps/webui/root` with the packages `chromium` and `font-inter`.
2. `dashcast` built with `GOOS=linux GOARCH=arm64 CGO_ENABLED=0`, copied to
   `/data/apps/webui/root/usr/local/bin/dashcast`.
3. The contents of `www/` copied to `/data/apps/webui/root/srv/www/`, and `start.sh` to
   `/data/apps/webui/`.
4. `/data/techo5-linux/rc.local` running `/data/apps/webui/start.sh`, so it starts at boot.
5. The dashboard set to *Streamed*, server `127.0.0.1:9555`, the key from `/data/apps/webui/key`,
   page *Web: Polar*, shown when idle.

To change the interface afterwards, copy the files over again:

```
scp -O -r polar-ui/www/. root@<address>:/data/apps/webui/root/srv/www/
```

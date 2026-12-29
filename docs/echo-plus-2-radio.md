# The Echo Plus 2nd gen's Zigbee and Thread radio

The Echo Plus 2nd gen has a radio inside for Zigbee and Thread. TECHO5 can hand it to your Home Assistant, so
you don't need a separate USB stick.

This is new and has been tried on one Echo. With Zigbee, ZHA connected to it. With Thread, a border router
joined an existing Thread network. **No Zigbee or Thread device has been joined through it yet**, so don't move
a network you depend on over to it.

## Zigbee or Thread

The radio runs one or the other, not both. Choose with **Radio protocol**, on the Echo's device page in Home
Assistant or on its setup page. Changing it loads other firmware onto the radio, which takes under a minute.
Leave the Echo plugged in while it does.

If the state says the firmware could not be loaded, turn the radio off and on again. It tries once more.

| Setting | Firmware | Use it with |
| --- | --- | --- |
| Zigbee (the default) | Amazon's, copied from your Echo's own Fire OS. TECHO5 doesn't ship it | ZHA |
| Thread | OpenThread, built by TECHO5 | OpenThread Border Router |

Keep Fire OS on the Echo: switching back to Zigbee needs Amazon's file from it.

Zigbee2MQTT doesn't work with this radio. Amazon's firmware is older than it accepts.

## Before you start

- Give the Echo a fixed address in your router. The steps below use `198.51.100.10`. Put in your own. The port
  is always **6638**.
- Turn on **Zigbee and Thread radio** on the Echo's device page. It's off until you do.
- Look at **Zigbee and Thread radio state** on the same page. When it says "Waiting for Home Assistant", it's
  ready.
- The connection has no password or encryption of its own. See
  [Who can reach it](zigbee-thread.md#who-can-reach-it).

## Zigbee with ZHA

Set **Radio protocol** to **Zigbee**, then add **Zigbee Home Automation** in Home Assistant with:

| Setting | Value |
| --- | --- |
| Serial device path | `socket://198.51.100.10:6638` |
| Radio type | EZSP |
| Port speed | 115200 |
| Flow control | None |

ZHA works with one radio at a time. If you already use it with another stick, don't add the Echo to it.

## Thread

1. Already have a Thread network, from a HomePod for example? Send its credentials to Home Assistant first.
   This needs the Home Assistant app on your iPhone or Android phone; the button isn't there in a web browser.
   Go to **Settings > Connectivity > Thread**, send the credentials, and make that network preferred.
2. If ZHA is using the Echo, disable it.
3. Set **Radio protocol** to **Thread** and wait a minute.
4. Start a border router, below, and add the **Open Thread Border Router** integration.
5. On the Thread page, check which network the Echo's border router is on. If it made a new one
   (`ha-thread-...`), open its menu and choose **Add to preferred network**.

### Home Assistant OS

Set up the **OpenThread Border Router** app as in [the 4th gen's steps](zigbee-thread.md#thread).

### Home Assistant in Docker

There are no apps here, so run the border router as a container on a Linux machine. Docker Desktop on Windows
or a Mac won't do. This uses [ownbee/hass-otbr-docker](https://github.com/ownbee/hass-otbr-docker), whose
author marks the network radio option as untested. It worked here on a Raspberry Pi 5.

The border router needs the machine to forward IPv6. Put this in `/etc/sysctl.d/60-otbr.conf`, with your
network interface in place of `eth0`, and run `sudo sysctl --system`:

```
net.ipv4.conf.all.forwarding = 1
net.ipv6.conf.eth0.accept_ra = 2
net.ipv6.conf.eth0.accept_ra_rt_info_max_plen = 64
net.ipv6.conf.all.forwarding = 1
```

Then, as `docker-compose.yml` in a folder of its own:

```yaml
services:
  otbr:
    image: ghcr.io/ownbee/hass-otbr-docker:latest
    container_name: otbr
    restart: unless-stopped
    network_mode: host
    privileged: true
    cap_add: [SYS_ADMIN, NET_ADMIN]
    devices:
      - /dev/net/tun:/dev/net/tun
    volumes:
      - ./data:/data
    environment:
      NETWORK_DEVICE: "198.51.100.10:6638"
      DEVICE: /tmp/ttyOTBR
      BAUDRATE: "115200"
      FLOW_CONTROL: "0"
      AUTOFLASH_FIRMWARE: "0"
      BACKBONE_IF: eth0
      FIREWALL: "1"
      NAT64: "0"
      OTBR_REST_PORT: "8081"
      OTBR_WEB: "0"
```

Run `docker compose up -d`, and give the integration the URL `http://localhost:8081`.

**Port 8081 is open to your whole network, without a password, and gives out the Thread network's key.** Close
it to other machines with your firewall if you don't trust everything on your network.

If the Echo and Home Assistant are the only two involved, nothing else is needed. If the border router runs on
a different machine from Home Assistant, add that machine's address on the Echo's setup page.

## Switching later

| To | Do this, in order |
| --- | --- |
| Thread | Disable ZHA. Set **Radio protocol** to **Thread**. Start the border router (`docker start otbr`). |
| Zigbee | Stop the border router (`docker stop otbr`). Set **Radio protocol** to **Zigbee**. Enable ZHA. |

On Home Assistant OS, start and stop the OpenThread Border Router app instead.

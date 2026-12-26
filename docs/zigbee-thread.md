# The Echo 4th gen's Zigbee and Thread radio

The round Echo 4th gen has a radio inside for Zigbee and Thread. Amazon used it for Alexa. TECHO5 can hand
it to your Home Assistant, so you don't need a separate USB stick.

This is new. So far the radio has started and heard other devices on one Echo. It hasn't run a home yet,
and nobody has tried it for long. Don't move a Zigbee or Thread network you depend on over to it. Try it
with a bulb or a plug you can spare.

Only the Echo 4th gen has this. No other device shows the switch.

## What you'll need

- An Echo 4th gen running TECHO5, with its Fire OS still on it. The radio uses a few of Amazon's own files.
  TECHO5 doesn't ship them. It reads them from your Echo.
- Home Assistant, already connected to the Echo with its encryption key. That's how TECHO5 devices are set
  up, so you most likely have this.
- Something in Home Assistant to run the network: Zigbee2MQTT for Zigbee, or an OpenThread border router for
  Thread. It's one or the other. The radio can't do both at once.

## Turn it on

1. In Home Assistant, open the Echo's device page and turn on **Zigbee and Thread radio**.
2. Look at **Zigbee and Thread radio state** on the same page. When it says "Waiting for Home Assistant",
   it's ready.

You can also do it on the Echo's setup page, on the Network tab. It's off until you turn it on, and while
it's off nothing is listening.

## Connect Home Assistant to it

> **Draft: these steps are still being written.** This section will cover Zigbee2MQTT and the OpenThread
> border router, step by step.

What they need to know is the Echo's IP address and the port, **6638**. Give the Echo a fixed address in
your router first, so it doesn't move.

## Who can reach it

The connection has **no password and no encryption of its own**. That's how these radios work over a
network. So the Echo is picky about who may connect:

- The address your Home Assistant is connected from. The Echo knows it, because Home Assistant has the
  Echo's key. If Home Assistant goes away, its address still works for 10 minutes, so a restart or an
  update doesn't cut you off.
- One more address, if you add it on the setup page. You only need it when Zigbee2MQTT or the border
  router runs on a different machine than Home Assistant.

Everyone else is hung up on right away. Connections over Tailscale or NetBird are too.

It goes by address, and that has limits. Anything else running on your Home Assistant machine can use the
radio. Someone already on your network who can take over that machine's address could too, and anyone who
can watch your network traffic can read what passes between it and the Echo. If you don't trust your
network, leave this off.

Only one program can use the radio at a time. If another one tries, it's turned away and the first one
keeps going. If the first one's machine has lost power, the Echo notices and lets the next one in after
about five seconds.

## If something goes wrong

| What the state says | What to do |
| --- | --- |
| Waiting for Home Assistant | The Echo is ready, but nothing has connected. Check the address and the port. If Home Assistant can't get in, use the Echo's IPv4 address, not a name. If Zigbee2MQTT runs on another machine, add that machine's IP address on the setup page. |
| In use, but it's not yours | Another program got there first. Stop the one you don't want, or turn the switch off and on. |
| Files the radio needs are missing from this device's Fire OS. | The radio can't work without Amazon's files, and this Echo no longer has them. |
| The radio's driver does not load. | Restart the Echo and turn the switch off and on. If it says the same, open an issue. |
| The radio stops as soon as it starts. | The Echo waits a little longer each time before it tries again. Turn the switch off and on to try right away. |
| This version of the device's system has no radio program. | Update the Echo. |
| The radio does not stop. Restart the device. | Pull the plug, wait a few seconds and plug it back in. |

Stuck on something else? Open an issue on GitHub. Say what the state says and what you're connecting
from.

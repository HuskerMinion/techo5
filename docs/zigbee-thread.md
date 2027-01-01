# The Echo 4th gen's Zigbee and Thread radio

The round Echo 4th gen has a radio inside for Zigbee and Thread. Amazon used it for Alexa. TECHO5 can hand
it to your Home Assistant, so you don't need a separate USB stick.

This is new. So far one Echo has run one relay, first on Zigbee and then on Thread, for a short test each.
Don't move a Zigbee or Thread network you depend on over to it. Try it with a bulb or a plug you can spare.

This page is about the Echo 4th gen. The Echo Plus 2nd gen has a radio too, which works differently:
[its own page](echo-plus-2-radio.md).

## What you'll need

- An Echo 4th gen running TECHO5, with its Fire OS still on it. The radio uses a few of Amazon's own files.
  TECHO5 doesn't ship them. It copies them from your Echo's own Fire OS the first time a program connects.
- Home Assistant, already connected to the Echo with its encryption key. That's how TECHO5 devices are set
  up, so you most likely have this.
- Something in Home Assistant to run the network: ZHA with Ziggurat for Zigbee, or an OpenThread border router
  for Thread. It's one or the other. The radio can't do both at once.

## Turn it on

1. In Home Assistant, open the Echo's device page and turn on **Zigbee and Thread radio**.
2. Look at **Zigbee and Thread radio state** on the same page. When it says "Waiting for Home Assistant",
   it's ready.

You can also do it on the Echo's setup page, on the Network tab. It's off until you turn it on, and while
it's off nothing is listening. The radio's driver loads when you first turn it on. It stays loaded until the
Echo restarts, even if you turn the switch off again.

## Connect Home Assistant to it

First, give the Echo a fixed address in your router, so it doesn't move. The steps below use
`198.51.100.10`. Put in your own. The port is always **6638**.

The very first connection takes longer, maybe half a minute. The Echo is copying the radio's files, and that
happens once.

> **What I've tried.** One Echo and one device, a Shelly 1PM Mini Gen4, in short runs.
>
> - Zigbee, with Ziggurat and the library ZHA uses: it joined, answered all 200 times I asked for its state, and
>   did all 10 on and off switches.
> - Thread, with the OpenThread Border Router app and the Shelly's beta Thread firmware: it joined and answered 80
>   of 80 pings, and switched on and off. A test Matter server added it and read its state 50 of 50 times.
>
> Both ran through port 6638, as yours will. The Matter test reached the radio over SSH. I didn't click through
> every screen in Home Assistant, so a label may be a little different.

The steps are for Home Assistant OS. Pick one of the three. Only one app can use the radio, so stop one before
you start another.

| You want | Use | Good for |
| --- | --- | --- |
| Zigbee | ZHA with Ziggurat, which is marked experimental. Start with this one | Plugs, relays and bulbs. Battery devices mostly won't join |
| Zigbee in Zigbee2MQTT | Zigbee2MQTT | The same, but some devices join and leave again |
| Thread, for Matter devices | OpenThread Border Router | Plugs, bulbs and most sensors. Only one relay tried on an Echo so far |

### Zigbee with ZHA

> **Already using ZHA with another stick?** Don't add the Echo to it. ZHA works with one radio at a time and will
> offer to move your whole network over. To try the Echo next to it, use [Zigbee2MQTT](#zigbee-with-zigbee2mqtt).

ZHA gets to the radio through an app called Ziggurat. Use it for things that plug in or are wired in.

Battery devices are a different story. They listen for a few hundredths of a second, and the answer has to come
all the way from Home Assistant. With an ordinary Wi-Fi delay, most tries to join failed in my simulated tests.
If you mainly have battery sensors, get a USB stick.

1. Go to **Settings > Apps > Install app**. Open the menu, choose **Repositories** and add
   `https://github.com/zigpy/addons`.
2. Install **Ziggurat Zigbee Server**. Turn on **Show unused optional configuration options** and set
   **Network Address** to `tcp://198.51.100.10:6638`. Save, turn on **Watchdog**, and start it.
3. Go to **Settings > Devices & services > Add integration** and pick **Zigbee Home Automation**.
4. Under **Serial device path**, type `ws://3ccd9485-ziggurat:9999` instead of picking a port.
5. When it asks for the **Adapter type**, pick the one that starts with **Ziggurat**.

Is a Shelly Gen4 relay slow? Turn off its Wi-Fi once it has joined. It has one radio for Wi-Fi and Zigbee. With
Wi-Fi on, about 45 messages in 60 reads went unanswered and were sent again, and the usual answer took 175 ms.
With Wi-Fi off, none in 100 did, and it took 23 ms. Shelly says holding its button for 5 seconds brings its
setup Wi-Fi back.

### Zigbee with Zigbee2MQTT

Some devices join and leave again, the Shelly Gen4 relays for one. Mine did it every time, and with Ziggurat it
stayed. The likely reason is the key. Zigbee2MQTT's `zoh` adapter gives every device the same well-known one,
and Ziggurat makes a new one for each device. I haven't proven that's why.

Simulated plug-in devices joined every time, even with a slow link. Battery devices have the same trouble as
with ZHA.

1. You need an MQTT broker first, such as the **Mosquitto broker** app.
2. Go to **Settings > Apps > Install app**. Open the menu, choose **Repositories** and add
   `https://github.com/zigbee2mqtt/hassio-zigbee2mqtt`.
3. Install **Zigbee2MQTT**. Leave `serial` empty on the **Configuration** tab. That page refuses `zoh`, the
   adapter you need.
4. On the **Info** tab, turn on **Watchdog**. When the link to the Echo drops, Zigbee2MQTT stops, and Watchdog
   starts it again. Your devices are still there.
5. Choose **Start**, then **Open Web UI**. The first start shows a setup page.
6. On its **Serial** tab, set **Port** to `tcp://198.51.100.10:6638` and **Adapter** to `zoh`. Pick a channel
   and choose **Submit**.

Already past the setup page? Put this in Zigbee2MQTT's `configuration.yaml` and restart the app:

```yaml
serial:
  port: tcp://198.51.100.10:6638
  adapter: zoh
```

### Thread

On a real Echo, this has run one Shelly relay, once and for a short time. Pings took 49 ms on average, and reading
its state over Matter usually took about 83 ms.

1. Already have a Thread network, from a HomePod for example? Join that one, so your devices share it. In the
   Home Assistant app on your phone, go to **Settings > Connectivity > Thread** and choose **Send credentials
   to Home Assistant**. Reload the page, and choose **Make preferred network** on it. Do this before you start
   the app in step 6. I haven't tried joining a HomePod's network. No Thread at home yet? Skip this step.
2. Go to **Settings > Apps > Install app** and install **OpenThread Border Router**. Don't start it yet.
3. On the **Configuration** tab, turn on **Show unused optional configuration options**.
4. Set these, and save:

   | Option | Value |
   | --- | --- |
   | Device | Any port in the list. It isn't used, but the app wants one |
   | Hardware flow control | Off |
   | Network Device | `198.51.100.10:6638` |

5. On the **Info** tab, turn on **Watchdog** and **Start on boot**. Don't skip Watchdog. The app stops every
   time it loses the Echo, and Watchdog is what starts it again.
6. Choose **Start**. Your border router shows up under **Settings > Connectivity > Thread**.

Then add your Matter devices from your phone, the usual way. I haven't tried that part. I gave my Shelly the
Thread network's details over Wi-Fi instead, through the API behind its settings page. Adding it over Bluetooth
from a computer failed, because the signal was weak.

Some battery devices only listen at set moments. Thread calls them synchronized sleepy devices. The Echo
can't hit those moments over Wi-Fi, so messages to them come late or get lost. In my simulated test, pings to
one all got lost. Battery devices that ask for their messages, the ordinary kind, worked fine.

## Who can reach it

The connection has **no password and no encryption of its own**. That's how these radios work over a
network. So the Echo is picky about who may connect:

- The address your Home Assistant is connected from. The Echo knows it, because Home Assistant has the
  Echo's key. If Home Assistant goes away, its address still works for 10 minutes, so a restart or an
  update doesn't cut you off.
- The IPv4 address of the same machine, if Home Assistant is connected over IPv6. The Echo finds it by the
  machine's network card. If the Echo can't be sure it's one machine, it doesn't let the address in.
  Some Wi-Fi extenders make everything behind them look like one machine. If Home Assistant is behind one,
  another device there could be let in instead.
- One more address, if you add it on the setup page. You only need it when Ziggurat, Zigbee2MQTT or
  the border router runs on a different machine than Home Assistant.

The Echo's firewall keeps the port closed to everyone else, and only opens it while the switch is on. TECHO5
checks the address again itself. Connections over Tailscale or NetBird are refused too.

It goes by address, and that has limits. Anything else running on your Home Assistant machine can use the
radio. Someone already on your network who can take over that machine's address could too, and anyone who
can watch your network traffic can read what passes between it and the Echo. With Thread, that includes the
keys the radio uses. If you don't trust your network, leave this off.

Only one program can use the radio at a time. If another one tries, it's turned away and the first one
keeps going. If the first one's machine has lost power, the Echo notices and lets the next one in after
about five seconds.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| Waiting for Home Assistant | The Echo is ready, but nothing has connected. Check the address and the port. If Home Assistant can't get in, use the Echo's IPv4 address, not a name. If it still can't, add Home Assistant's IPv4 address on the setup page. If Ziggurat or Zigbee2MQTT runs on another machine, add that machine's IP address on the setup page. |
| In use, but it's not yours | Another program got there first. Stop the one you don't want, or turn the switch off and on. |
| Something about Fire OS or the radio's files | The radio can't work without Amazon's files, and this Echo doesn't have them any more, or can't read them. |
| Something about the driver | Restart the Echo and turn the switch off and on. If it says the same, open an issue. |
| The radio is in use. | An earlier run hasn't let go of it yet. Wait a few seconds and connect again. If it stays, restart the Echo. |
| The radio did not answer in time. | Turn the switch off and on. If it says the same, restart the Echo. |
| The device's firewall did not let Home Assistant in to the radio. | It's tried again every minute. If it stays, restart the Echo. |
| The radio stops as soon as it starts. | The Echo waits a little longer each time before it tries again. Turn the switch off and on to try right away. |
| This version of the device's system has no radio program. | Update the Echo. |
| The radio does not stop. Restart the device. | Pull the plug, wait a few seconds and plug it back in. |
| Ziggurat, the border router or Zigbee2MQTT stays stopped | Watchdog gives up after five failed tries. Start the app by hand. |
| "RCP is missing required capabilities" in the border router's log | Update the Echo. |
| Zigbee2MQTT refuses the settings on its Configuration tab | Remove `adapter` there, and set it on the setup page. |
| A Zigbee device joins Zigbee2MQTT and leaves again | Use ZHA with Ziggurat. |
| A battery Zigbee device won't join | Try a few more times, with better Wi-Fi at the Echo. It may never join. |

Stuck on something else? Open an issue on GitHub. Say what you see and what you're connecting from.

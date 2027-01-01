# What's new

Every bigger change from September 2026 on, newest first. Each [release](https://github.com/HuskerMinion/techo5/releases) lists the rest.

- 🎵 **Music and the shopping list as home pages, your own doorbell, Amazon's engine on two more Echos** (v1.6.94,
  spot-v1.4.94, dot-v1.0.122). Music and your shopping list can be home pages on the Show ([#1451](https://github.com/HuskerMinion/techo5/pull/1451),
  thanks adocampo). The doorbell can ring with a recording you upload ([#1460](https://github.com/HuskerMinion/techo5/pull/1460), thanks DevFlorian).
  "Anything the assistant should know" can be linked or copied between your devices
  ([D1469](https://github.com/HuskerMinion/techo5/discussions/1469), thanks dzats2019). Dashcast can show pages larger or smaller
  ([#1428](https://github.com/HuskerMinion/techo5/pull/1428), thanks chrisboyle). Amazon's "Alexa" works on the Echo Pop ([dot#258](https://github.com/HuskerMinion/techo5-dot/issues/258), thanks PlasmaSoftUK) and the
  Echo Plus 2nd gen, which also plays with Fire OS's own speaker tuning ([#1473](https://github.com/HuskerMinion/techo5/pull/1473), thanks HOW-YOU1). "Alexa, what time is it" in one
  breath keeps its first word when Home Assistant listens for the wake word ([#1472](https://github.com/HuskerMinion/techo5/pull/1472), thanks HeimdallMidgard). Pausing one device
  in an AirPlay group pauses only that one ([dot#249](https://github.com/HuskerMinion/techo5-dot/issues/249), [dot#250](https://github.com/HuskerMinion/techo5-dot/issues/250), thanks JLIspace). A reply sent to another TECHO5 speaker is as loud
  as its own ([#1481](https://github.com/HuskerMinion/techo5/issues/1481), thanks bongkage). Nearest device tells devices apart in a quiet room, so update all your devices
  together ([#1415](https://github.com/HuskerMinion/techo5/issues/1415), thanks dev-z). An update fits beside Amazon's wake word files on the 2019 Echo Dot 3rd gen, from the next update on
  ([dot#189](https://github.com/HuskerMinion/techo5-dot/issues/189), thanks benlewisbot and dzats2019).
- 🧠 **Realtime voice remembers, and unmute from Home Assistant on two more Shows** (v1.6.93, spot-v1.4.93,
  dot-v1.0.121). For five minutes after an answer, realtime voice knows what you just talked about
  ([#1392](https://github.com/HuskerMinion/techo5/pull/1392), thanks markusbaumg). It can run Home Assistant scripts you pick, one after another
  ([#1391](https://github.com/HuskerMinion/techo5/pull/1391), thanks markusbaumg), and its instructions can be 6,000 characters long
  ([#1434](https://github.com/HuskerMinion/techo5/pull/1434), thanks markusbaumg). Home Assistant can undo its own mute on the Echo Show 5
  1st gen and the Echo Show 8 1st gen ([#902](https://github.com/HuskerMinion/techo5/issues/902), thanks BenHur2018 and apnar). Dates, weather and voice phrases come in
  Lithuanian ([#1423](https://github.com/HuskerMinion/techo5/pull/1423), thanks masimusas). An add-on can connect to a Bluetooth device it names, once
  you agree ([#1409](https://github.com/HuskerMinion/techo5/pull/1409), thanks dwyschka), and a home screen from an add-on can draw the timers
  ([#1406](https://github.com/HuskerMinion/techo5/pull/1406), thanks mohoel). The first word after the wake word isn't lost when Home Assistant
  confirms it ([#1444](https://github.com/HuskerMinion/techo5/issues/1444), thanks chrisby4563). The Echo Dot 5th gen with clock dims further in a dark
  room ([#1445](https://github.com/HuskerMinion/techo5/pull/1445), thanks mpross512), and an Echo's Wi-Fi that stays off is brought back without
  unplugging it. On Linux 6.18, the Echo Show 5 1st gen's camera uses its JPEG encoder
  ([#1410](https://github.com/HuskerMinion/techo5/pull/1410), thanks filiporlo). On the Lenovo Smart Clock 1st gen, video plays.
- 📡 **The Echo Plus 2nd gen, the Lenovo Smart Display 8, and quiet hours of your own** (v1.6.92, spot-v1.4.92,
  dot-v1.0.120). The Echo Plus 2nd gen is supported, and can be Home Assistant's Zigbee or Thread radio
  ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-lidar.md), thanks LeagueRaINi and davidwatters). The Lenovo Smart Display 8 is
  supported, with an image you build yourself ([guide](https://github.com/HuskerMinion/techo5-lenovo/blob/main/docs/install-amber.md), [#1288](https://github.com/HuskerMinion/techo5/issues/1288), thanks trader987).
  Quiet hours can have their own start and end ([#1379](https://github.com/HuskerMinion/techo5/issues/1379), thanks dabo53ck). Long titles slide on Now Playing
  ([#1313](https://github.com/HuskerMinion/techo5/issues/1313), thanks trader987). Drawn dashboards show graphs from an apexcharts-card ([#1360](https://github.com/HuskerMinion/techo5/issues/1360), thanks ksuvar).
  An intercom call rings for a minute ([#1374](https://github.com/HuskerMinion/techo5/issues/1374), thanks SK19XX). "Home Assistant" as the wake word can wake the
  device ([#1385](https://github.com/HuskerMinion/techo5/issues/1385), thanks Telium-io). The Dots, the Echo 4th gen and the Echo Input can undo a mute that Home
  Assistant made ([#1373](https://github.com/HuskerMinion/techo5/issues/1373), thanks apnar). The Echo Dot 2nd gen can lend Home Assistant its Bluetooth connections
  ([techo5-dot#236](https://github.com/HuskerMinion/techo5-dot/issues/236), thanks 95gabor and Seji64). The Echo Spot reads its light right on Linux 6.18
  ([techo5-spot#25](https://github.com/HuskerMinion/techo5-spot/issues/25), thanks goncal), and the Echo 2nd gen has Bluetooth again on Linux 6.1 ([techo5-dot#211](https://github.com/HuskerMinion/techo5-dot/issues/211), thanks
  ghry5). The Echo Dot 5th gen's install has nothing left to compile.
- 🕰️ **The Echo Dot 5th gen with clock, pictures that fade, and live voice for add-ons** (v1.6.91, spot-v1.4.91,
  dot-v1.0.119). The Echo Dot 5th gen with clock is supported, with its display
  ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-cannoli.md), [#1053](https://github.com/HuskerMinion/techo5/issues/1053), thanks
  DieSchatten and graetzu). A picture card on a drawn dashboard can fade to its new picture ([#1349](https://github.com/HuskerMinion/techo5/issues/1349), thanks
  bongkage). An add-on can hold a live voice conversation, on a wake word you give it ([#1276](https://github.com/HuskerMinion/techo5/issues/1276), thanks
  getOffIt). The 1st gen Echo Show 8's camera works on units where the picture stayed black ([#1303](https://github.com/HuskerMinion/techo5/issues/1303), thanks
  dabo53ck). The Echo Show 5 on Linux 6.18 restarts on its own when Wi-Fi gets stuck. The 1st gen Echo Show 8 on Linux
  6.18 gets a fix for a blurry, flickering picture ([#1344](https://github.com/HuskerMinion/techo5/pull/1344), thanks borky and leonw-04). The Echo Pop's light bar
  fills from left to right, and it has five segment lights instead of twelve ([techo5-dot#219](https://github.com/HuskerMinion/techo5-dot/issues/219), thanks
  thecodecommander2580). The Echo 2nd gen's Wi-Fi stays up on Linux 6.1 ([techo5-dot#211](https://github.com/HuskerMinion/techo5-dot/issues/211), thanks ghry5). The log no
  longer grows without a limit ([#1343](https://github.com/HuskerMinion/techo5/issues/1343), thanks Nixo-ID). Lenovo's displays have their own repository,
  [techo5-lenovo](https://github.com/HuskerMinion/techo5-lenovo).
- 🌊 **A new start logo, the 1st gen Echo Show 8 on Linux 6.18, and tone controls on the setup page** (v1.6.90,
  spot-v1.4.90, dot-v1.0.118). The Echo Shows and the Spot start with a small, sharp TECHO5 logo whose waves
  move until the clock is up. On Linux 6.18 it also shows while an add-on opens ([#1299](https://github.com/HuskerMinion/techo5/issues/1299), thanks Mentai87).
  The 1st gen Echo Show 8 can move to TECHO5's own Linux 6.18, and its 4.9 system stays on it
  ([guide](install.md#the-1st-gen-show-8-on-linux-618)). Bass, Treble and Speaker EQ are on the setup page
  ([#1247](https://github.com/HuskerMinion/techo5/issues/1247), thanks cwendel16834). The first requests after an unmute are loud enough again ([techo5-dot#182](https://github.com/HuskerMinion/techo5-dot/issues/182), thanks
  caviglia80), and a tap soon after an answer starts listening again ([#1242](https://github.com/HuskerMinion/techo5/issues/1242), thanks CodeFinder2). An Echo Show
  on the 4.9 kernel resets its sound by itself when it breaks up ([#1283](https://github.com/HuskerMinion/techo5/issues/1283), thanks Open-Supporter). The camera
  view is faster ([#1297](https://github.com/HuskerMinion/techo5/issues/1297), thanks trader987). The Spot can hide the menu button on its Rooms page ([#1286](https://github.com/HuskerMinion/techo5/issues/1286),
  thanks dabo53ck). The Echo 2nd gen can lend Home Assistant its Bluetooth connections ([#1274](https://github.com/HuskerMinion/techo5/issues/1274), thanks
  daloki83). The Echo 4th gen restarts more cleanly ([techo5-dot#203](https://github.com/HuskerMinion/techo5-dot/issues/203), thanks apnar).
- 📻 **"Stop" heard better, and Bluetooth, the jack and a Zigbee radio on the Echo 4th gen** (v1.6.89,
  spot-v1.4.89, dot-v1.0.117). "Stop" is heard much better while a device talks or plays music
  ([#1261](https://github.com/HuskerMinion/techo5/issues/1261), thanks Binaryman1979). The Echo 4th gen plays music from your phone over Bluetooth. Its 3.5 mm
  jack works for headphones or as a line in. It can also be a Zigbee and Thread radio for Home Assistant, off
  until you turn it on ([guide](zigbee-thread.md)). The Echo Dot 5th gen understands requests over music better.
  The Echo Dot 4th gen with clock shows the temperature outside after a weather question ([#1269](https://github.com/HuskerMinion/techo5/issues/1269), thanks
  dev-z). The Echo Spot's night clock can be brighter ([#840](https://github.com/HuskerMinion/techo5/issues/840), thanks Mentai87). The TECHO5 logo shows early
  on the Echo Show 5 and Echo Spot with Linux 6.18 ([#1264](https://github.com/HuskerMinion/techo5/issues/1264), thanks Mentai87). The Echo Pop installs on units
  Fire OS has updated ([techo5-dot#143](https://github.com/HuskerMinion/techo5-dot/issues/143), thanks rqffael), pairs with a phone ([#1257](https://github.com/HuskerMinion/techo5/issues/1257), thanks anasyd) and has a Wi-Fi
  address of its own ([techo5-dot#197](https://github.com/HuskerMinion/techo5-dot/issues/197), thanks dev-z). Music no longer stays silent until the next restart
  ([techo5-dot#199](https://github.com/HuskerMinion/techo5-dot/issues/199), thanks dev-z). Reactor is a new wake effect ([#1260](https://github.com/HuskerMinion/techo5/issues/1260), thanks LoganSample680). Every add-on has
  a switch in Home Assistant ([#1262](https://github.com/HuskerMinion/techo5/issues/1262), thanks gitze).
- 📷 **The 1st gen Echo Show 5 on Linux 6.18, cameras and voice commands for add-ons, updates without
  internet** (v1.6.88, spot-v1.4.88, dot-v1.0.115). The 1st gen Echo Show 5 can move to TECHO5's own Linux
  6.18, and its 4.9 system stays on it ([guide](install.md#the-1st-gen-show-5-on-linux-618)). An add-on you
  allow can open a camera on your screen ([#1191](https://github.com/HuskerMinion/techo5/issues/1191), thanks Micha7719). It can also give the assistant commands
  of its own, or keep listening after an answer ([#1182](https://github.com/HuskerMinion/techo5/issues/1182), thanks Micha7719). An add-on can show the lights an
  answer is about, and you can tap them ([#1167](https://github.com/HuskerMinion/techo5/issues/1167), thanks kewe87). Music from an add-on shows on Now Playing
  ([#1210](https://github.com/HuskerMinion/techo5/issues/1210), thanks gitze). A device can update from a folder on your own network
  ([techo5-spot#22](https://github.com/HuskerMinion/techo5-spot/issues/22), thanks tilas711). The Echo Spot's
  clock shows your next alarm ([techo5-spot#23](https://github.com/HuskerMinion/techo5-spot/issues/23), thanks
  pughjsus). You type how many seconds each clock face stays up ([#1225](https://github.com/HuskerMinion/techo5/issues/1225), thanks adocampo). **Mark as read**
  hides a weather warning's badge until the alerts change ([#1185](https://github.com/HuskerMinion/techo5/issues/1185), thanks dpakkia). Updates need less room
  on the Echo Dot 4th and 5th gen ([techo5-dot#177](https://github.com/HuskerMinion/techo5-dot/issues/177),
  thanks acuszka). A timer that comes back after a power cut rings again ([#1235](https://github.com/HuskerMinion/techo5/issues/1235), thanks ksuvar).
- 🐧 **The Echo Spot and the Echo Dot 4th gen on Linux 6.18, Bluetooth on the Dot 4, the 2019 Echo Dot 3rd
  gen** (v1.6.87, spot-v1.4.87, dot-v1.0.114). The Echo Spot ([guide](spot-618.md)) and the Echo Dot 4th gen without a clock
  ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-brownie.md#dot-4-on-linux-618)) can move to
  TECHO5's own Linux 6.18, and go back to 4.9. Bluetooth and the 3.5 mm jack work on the Echo Dot 4th gen,
  with or without a clock ([techo5-dot#128](https://github.com/HuskerMinion/techo5-dot/pull/128),
  [#1072](https://github.com/HuskerMinion/techo5/pull/1072), thanks dev-z). TECHO5 runs on the 2019 model of
  the Echo Dot 3rd gen ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-crumpet.md),
  thanks Jer0). The Echo Dot 4th gen with clock gets a fix
  for restarts that could leave it with damaged memory. A running timer shows over a dashboard ([#1152](https://github.com/HuskerMinion/techo5/issues/1152), thanks
  proletentoaster). You can swipe back through a long answer
  ([#1181](https://github.com/HuskerMinion/techo5/pull/1181), thanks Micha7719). An add-on you allow can read
  the titles and times on your calendar ([#1147](https://github.com/HuskerMinion/techo5/issues/1147), thanks
  caboosesw), and on a Dot it can use the action button
  ([#1143](https://github.com/HuskerMinion/techo5/pull/1143), thanks rhd944dot1). You choose the ring's colors
  for timers and alarms ([#1176](https://github.com/HuskerMinion/techo5/pull/1176), thanks louis-lau). The end of
  an Amazon wake word no longer gets into your request
  ([#1155](https://github.com/HuskerMinion/techo5/issues/1155), thanks mnbf9rca).
- 🔊 **The Echo 4th gen, the Echo Dot 4th gen with clock, your own sounds for add-ons** (v1.6.86,
  spot-v1.4.86, dot-v1.0.113). TECHO5 runs on the Echo 4th gen
  ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-laser.md)) and on the Echo Dot
  4th gen with clock ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-ganache.md)),
  both thanks to A-x-0. The 1st gen Lenovo Smart Clock has an installer, thanks to SwayneManor
  ([guide](install-sparrow.md)). An add-on you allow can play WAV files you upload
  ([#962](https://github.com/HuskerMinion/techo5/issues/962), thanks Noursme). The Now Playing star shows and changes your Music Assistant favorites
  ([#1120](https://github.com/HuskerMinion/techo5/issues/1120), thanks jokerigno). With your own text-to-speech server, a reply starts playing while the rest is
  still being made ([#1096](https://github.com/HuskerMinion/techo5/pull/1096), thanks coo-ona). The buttons on a Bluetooth speaker control the device
  where its kernel allows it ([#1128](https://github.com/HuskerMinion/techo5/issues/1128), thanks dr-nero). Presence on the Dot 4 and Dot 5 ignores more moving
  air ([#1077](https://github.com/HuskerMinion/techo5/issues/1077), thanks mactron254).
- 🐧 **The Echo Show 5 2nd gen on Linux 6.18, weather for add-ons, your network's time servers, smaller Dot
  updates** (v1.6.85, spot-v1.4.85, dot-v1.0.112). `tools/install-cronos618.py` moves a 2nd gen Show 5 already
  running TECHO5 to TECHO5's own Linux 6.18 kernel, with the GPU drawing the screen and hardware video; the 4.9
  system stays beside it, `techo5 tools kernel restore --to-4.9` (and `--to-6.18`) goes either way, and a 6.18
  kernel that doesn't settle within three starts goes back to 4.9 by itself
  ([install guide](install.md#the-2nd-gen-show-5-on-linux-618)); an add-on allowed to read the weather
  gets the forecast the device shows ([#973](https://github.com/HuskerMinion/techo5/issues/973), thanks
  caboosesw); with no time server set, the clock asks the NTP servers your router offers over DHCP first and the
  Time server card says when it last synced ([#1098](https://github.com/HuskerMinion/techo5/issues/1098),
  [#1099](https://github.com/HuskerMinion/techo5/issues/1099), thanks kquinsland01); Echo Dot 4th and 5th gen
  updates download only the files that changed and build the new version beside the running one; the Spot's
  camera runs at about 29 frames a second, where it was about 16
  ([#1088](https://github.com/HuskerMinion/techo5/pull/1088), thanks samphonic); nearest device shares a wake
  word with up to 64 other devices ([#1090](https://github.com/HuskerMinion/techo5/issues/1090), thanks
  robertregina59); and [docs/network.md](network.md) lists every internet host a device contacts
  ([#1102](https://github.com/HuskerMinion/techo5/issues/1102)).
- 🧩 **Install your own add-on, your music library on the screen, names on your router** (v1.6.84,
  spot-v1.4.84, dot-v1.0.111). The setup page's Add-ons card installs an add-on you made or were given from its
  address, after showing what it asks for; it never runs as root
  ([#966](https://github.com/HuskerMinion/techo5/issues/966)); Home Assistant can put the Music Assistant
  library up on a Show (`library_show`, [D1078](https://github.com/HuskerMinion/techo5/discussions/1078));
  the Echo Show 5 2nd gen gets a software mute beside the button's hardware latch
  ([#1083](https://github.com/HuskerMinion/techo5/issues/1083)); devices send their name as their DHCP
  hostname ([#1010](https://github.com/HuskerMinion/techo5/pull/1010), thanks meerkatzenwildschein);
  dashboard tiles say what their entities are doing in the screen's language
  ([#1093](https://github.com/HuskerMinion/techo5/issues/1093), thanks matzZz); the night clock wanders a few
  pixels against image retention ([#1065](https://github.com/HuskerMinion/techo5/issues/1065), thanks
  gurrier); the Spot draws its ring and rounded shapes anti-aliased
  ([#1085](https://github.com/HuskerMinion/techo5/pull/1085), thanks samphonic); and the Dots' system image
  is smaller, leaving more room for Dot 4 and Dot 5 updates
  ([#1073](https://github.com/HuskerMinion/techo5/issues/1073)).
- 🍿 **The Echo Pop, Amazon's other wake words, IPv6-only Wi-Fi** (v1.6.81 to v1.6.83, spot-v1.4.81 to
  spot-v1.4.83, dot-v1.0.108 to dot-v1.0.110). The Echo Pop 1st gen is supported on TECHO5's own Linux 6.18
  kernel, installed from stock with a backup first
  ([docs/install-churro.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-churro.md));
  "Alexa (Amazon's engine)" works on the Echo Show 8 2nd gen
  ([#866](https://github.com/HuskerMinion/techo5/issues/866), thanks mactron254, stoney66 and doctorwho68)
  and can take Amazon's other wake words too (Computer, Echo, Amazon and the rest a Fire OS holds), ticked
  from a list your browser reads from the file in about 40 seconds, or from another Echo's file; a device on
  a Wi-Fi with no IPv4 stays connected over its own IPv6 address
  ([#1063](https://github.com/HuskerMinion/techo5/issues/1063), thanks samphonic); and a Tessera value too
  long for its line goes on two lines ([#1061](https://github.com/HuskerMinion/techo5/pull/1061), thanks chroma28).
- 🗣️ **Amazon's wake engine on the Echo Shows, wake words replaced in place** (v1.6.80, spot-v1.4.80,
  dot-v1.0.107, Panel 0.1.505092). A Show can use "Alexa (Amazon's engine)", taken on the device from its own
  Fire OS backup or Amazon's full update file for the same model, with nothing shipped or downloaded
  ([#866](https://github.com/HuskerMinion/techo5/issues/866), thanks abort-retry-ignore and anthony0585); the
  Echo 2nd gen's engine wakes on every "Alexa" again (thanks TimHorgan); an owner's own wake word sent again
  replaces its model while the device listens; Tessera tiles speak the screen's language and show their chosen
  second line ([#1031](https://github.com/HuskerMinion/techo5/pull/1031), thanks tioan;
  [#1048](https://github.com/HuskerMinion/techo5/issues/1048), thanks thegreentoolboxguy); "Ask to be let in"
  waits three minutes ([#1059](https://github.com/HuskerMinion/techo5/issues/1059), thanks greenmoos3); and the
  Dot 5 installer accepts Fire OS 8888
  ([techo5-dot#105](https://github.com/HuskerMinion/techo5-dot/issues/105), thanks Rutkv0).
- 🌙 **Night clock digits, thermostat presets, Bluetooth Wi-Fi setup from any browser** (v1.6.79,
  spot-v1.4.79, dot-v1.0.106, Panel 0.1.504012). The night clock's digits get a brightness of their own, 1 to 5
  ([#1037](https://github.com/HuskerMinion/techo5/issues/1037), thanks gurrier); a thermostat's sheet shows its
  presets ([#1021](https://github.com/HuskerMinion/techo5/pull/1021), thanks chroma28); Wi-Fi setup over
  Bluetooth works from Windows and Android browsers, with every pairing made during it removed afterward
  ([techo5-dot#122](https://github.com/HuskerMinion/techo5-dot/issues/122), thanks SkaFUU); the Echo Dot 4th
  gen with the AK5704 and MAX98396 is supported
  ([techo5-dot#121](https://github.com/HuskerMinion/techo5-dot/issues/121), thanks DanielParty); a Dot 4 or 5
  with Fire OS kept empties its spare slot when an update would not fit
  ([#1041](https://github.com/HuskerMinion/techo5/issues/1041), thanks martin-st-81); and Wi-Fi recovers when
  the router stops answering ([#1040](https://github.com/HuskerMinion/techo5/issues/1040), thanks MallosWho).
- 🛡️ **The alarm keypad first, replies once on Music Assistant, Wall Clock sync, add-on video** (v1.6.78,
  spot-v1.4.78, dot-v1.0.105, Panel 0.1.502118). A Home Assistant alarm going off now takes the screen from an
  add-on, so its disarm keypad is never hidden; a reply sent to a Music Assistant player no longer plays on the
  Echo as well ([D968](https://github.com/HuskerMinion/techo5/discussions/968), thanks appsmj); the Echo Wall
  Clock gets a last-sync sensor and a Sync button
  ([techo5-dot#117](https://github.com/HuskerMinion/techo5-dot/issues/117), thanks dzats2019); the Echo 2nd gen
  loads "Alexa (Amazon's engine)" ([#866](https://github.com/HuskerMinion/techo5/issues/866), thanks ghry5); the
  Meta Portal TV plays replies on its own speaker
  ([techo5-panel#18](https://github.com/HuskerMinion/techo5-panel/issues/18), thanks MallosWho); and add-ons get
  `delay_ms` for in-sync audio ([#1027](https://github.com/HuskerMinion/techo5/pull/1027), thanks gitze) and a
  hardware video API, which plays on the 6.18 Show 5 2nd gen build first.
- 🔁 **Swipe through your faces, Tessera graphs and covers, Dot 4/5 updates in place** (v1.6.77,
  spot-v1.4.77, dot-v1.0.104, Panel 0.1.501704). The Screen tab picks which clock styles and add-on home faces
  a swipe goes through, and can step through them on its own
  ([#974](https://github.com/HuskerMinion/techo5/issues/974)); Tessera draws sensor history, opens a sheet for
  a vacuum and shows what's playing (thanks tioan); running timers show on Now Playing; weather art can come
  now and then between photos ([#1001](https://github.com/HuskerMinion/techo5/issues/1001), thanks temp); and an
  Echo Dot 4th or 5th gen with Fire OS kept updates in place from Home Assistant
  ([techo5-dot#113](https://github.com/HuskerMinion/techo5-dot/issues/113)).
- 🚨 **Alarm panels on the dashboard, "Alexa (Amazon's engine)" on the Dots, `volume.set`** (v1.6.76,
  spot-v1.4.76, dot-v1.0.103, Panel 0.1.500465). A tap on an alarm panel's tile opens its arm buttons and a
  keypad for the code, which goes straight to Home Assistant; on Tessera an alarm going off wakes the screen
  with the keypad ([#999](https://github.com/HuskerMinion/techo5/issues/999)). The Dots can run Amazon's own
  wake word engine, copied from the unit's own Fire OS when chosen and run sandboxed, nothing of Amazon's
  shipped ([#866](https://github.com/HuskerMinion/techo5/issues/866)); add-ons can set the volume and mute
  ([#994](https://github.com/HuskerMinion/techo5/pull/994)); and Dutch is complete again.
- 👆 **Add-on pages that answer a voice request show right away, and `audio.state`** (v1.6.75,
  spot-v1.4.75, dot-v1.0.102, Panel 0.1.499182). A page an add-on puts up in answer to a voice request comes
  up at once with the turn drawn over it, and a follow-up question keeps it there
  ([#989](https://github.com/HuskerMinion/techo5/issues/989)); an add-on playing its own audio is told when the
  device needs the speaker ([#981](https://github.com/HuskerMinion/techo5/issues/981)); a login banner with
  the kernel, CPU temperature, muted microphones and boot slot on every device; and Spot settings rows that
  no longer cut their words off.
- 🔒 **The setup page over HTTPS or the tailnet only, alarm length, Shuffle and Repeat, Panel portrait**
  (v1.6.74, spot-v1.4.74, dot-v1.0.101, Panel 0.1.498258). Opt-in HTTPS with a certificate of your own
  ([#976](https://github.com/HuskerMinion/techo5/issues/976)) and a switch to open the setup page only over
  the tailnet ([#975](https://github.com/HuskerMinion/techo5/issues/975)); how long an alarm rings
  ([#977](https://github.com/HuskerMinion/techo5/issues/977)); Shuffle and Repeat on Now Playing; an add-on
  page that stands in for the forecast page ([#903](https://github.com/HuskerMinion/techo5/issues/903));
  a TECHO5 Panel that turns to portrait with the tablet ([#972](https://github.com/HuskerMinion/techo5/issues/972));
  and calls no longer woken by the other end's wake word ([#948](https://github.com/HuskerMinion/techo5/issues/948)).
- 🗣️ **Wake words from add-ons, and a certificate authority of your own** (v1.6.73, spot-v1.4.73,
  dot-v1.0.100). An add-on granted `wake.detect` can bring up to 8 wake words of its own, listed as
  "<word> (<add-on>)" in the wake word lists, and a wake it reports takes the same path as TECHO5's own
  ([#866](https://github.com/HuskerMinion/techo5/issues/866), [docs](addon-wake-plan.md)). The setup
  page's Network tab takes a certificate authority of your own, for servers on your network with
  certificates from it ([#949](https://github.com/HuskerMinion/techo5/pull/949), thanks zstinnett). Add-ons
  hear when a reply's audio starts ([#962](https://github.com/HuskerMinion/techo5/issues/962), thanks
  Noursme); a follow-up turn opens as the question finishes, so a quick answer keeps its first word
  ([#960](https://github.com/HuskerMinion/techo5/issues/960), thanks gitze); saved Wi-Fi networks keep
  the one you chose last first ([#894](https://github.com/HuskerMinion/techo5/issues/894), thanks
  jukoe55); Now playing's "Strip at once" goes straight to the strip
  ([#964](https://github.com/HuskerMinion/techo5/issues/964), thanks FelixxMo); the clock's weather corner
  drifts a little against burn-in ([#892](https://github.com/HuskerMinion/techo5/issues/892), thanks
  nolraM-g); and the Echo 2nd gen no longer shuts off at full volume
  ([#951](https://github.com/HuskerMinion/techo5/issues/951), thanks thegreentoolboxguy).
- 📞 **Your voice gets through while the far end talks** (v1.6.72, spot-v1.4.72, dot-v1.0.99). During
  a call or Drop In the device tells someone speaking in the room from the far end's own sound: with
  Wake word during calls on, the wake word and the hang-up word work while the far end talks, and the
  far end's sound still can't end the call ([#484](https://github.com/HuskerMinion/techo5/issues/484),
  thanks rabacen; [#948](https://github.com/HuskerMinion/techo5/issues/948), thanks gungun974). Skip
  certificate checks now covers media streams and the other downloads (the updater stays checked), from boot
  ([#953](https://github.com/HuskerMinion/techo5/issues/953), thanks mzsven); a slideshow folder walk
  that breaks off keeps the photos it read ([#940](https://github.com/HuskerMinion/techo5/issues/940),
  thanks rubenzori86); calendar events with a DURATION end at their hour across a change of clocks
  ([#952](https://github.com/HuskerMinion/techo5/issues/952), thanks Xeltic69); installed add-ons show
  as rows on the setup page; and the Lenovo ThinkSmart View's images are built from the release tag
  and published with the release.
- 🖼️ **Slideshow photo source, On this day, and timers in Home Assistant** (v1.6.71, spot-v1.4.71,
  dot-v1.0.98). The slideshow's photos are set on the setup page or from Home Assistant: several
  folders or albums, folders left out, NAS system folders skipped (#940, thanks rubenzori86), a long
  press to hide a photo or folder, and On this day memories. The device's timers show in Home
  Assistant's timer list and can be controlled there (#755, thanks tioan). Stock wake words survive
  Purge cache and can be removed, put back or replaced; a frozen Show 5, Show 8 1st gen or Spot
  restarts itself; and the Echo Dot 4th gen plays Fire OS's own speaker tuning (#913, thanks
  donny741).
- 🔇 **Room audio stays out of conversations, and quick radio steps** (v1.6.70, spot-v1.4.70,
  dot-v1.0.97). An add-on allowed to hear the room gets nothing from the first ring of a call, Drop
  In or intercom, or the start of a talk through a camera, until a second after it ends; and back and
  forward tapped faster than stations start now land every step as a station (D935, thanks rajil).
- 🧩 **Add-on home faces, room audio and tone** (v1.6.69, spot-v1.4.69, dot-v1.0.96). An add-on can
  offer its page as the home screen, picked in Clock style, draw picture layouts and drive the
  built-in radio (`face1`, `look1`, `radio1`); one you allow can hear the room for sound alerts, never
  while muted and always with a mark on screen and a Home Assistant sensor (`mic1`); and one can shape
  the sound with tone filters (`sound1`), as the new Mid EQ add-on does with gitze's three mid bands
  ([#927](https://github.com/HuskerMinion/techo5/issues/927)). Also: Ogg radio streams, the Show's
  back and forward stepping through stations, and a Wi-Fi fix for the MT7668 Shows against nearby
  phones' sharing traffic ([#917](https://github.com/HuskerMinion/techo5/issues/917)).
- 🗣️ **Home Assistant's Voice Support** (v1.6.68, spot-v1.4.68, dot-v1.0.95). With Home Assistant
  2026.12's Next-generation voice and the Voice Support app, a device sends the two seconds before its
  wake word so Home Assistant can check the word a second time and, when several satellites hear it,
  let the clearest answer ([#795](https://github.com/HuskerMinion/techo5/issues/795)). Nothing to set;
  it only turns on for wake words the app checks.
- 🖌️ **Skins as packs, and skins from add-ons** (v1.6.67, spot-v1.4.67, dot-v1.0.94). Every skin is
  a pack of colors, fonts, card shapes and pictures that must read at 4.5:1 before it is used, with a
  new Field notes skin; an add-on can offer a skin of its own, with frosted or glowing cards kept
  readable over any picture (`skin1`, [docs/addon-api.md](addon-api.md)). A Show with a camera
  joins Wi-Fi from a QR code ([#577](https://github.com/HuskerMinion/techo5/issues/577)); the
  free flash is trimmed weekly at night; auto-brightness ignores a hand reaching for the screen; an
  add-on's card can be one line by the clock
  ([#898](https://github.com/HuskerMinion/techo5/pull/898)); AirPlay no longer stutters on the Echo
  2nd gen ([dot#96](https://github.com/HuskerMinion/techo5-dot/issues/96)); and the Echo Dot 3rd gen
  plays through Amazon's own speaker tuning
  ([dot#73](https://github.com/HuskerMinion/techo5-dot/issues/73)).
- 🎨 **The GPU draws the screen on every Echo screen and the Skylight** (v1.6.66, spot-v1.4.66, dot-v1.0.93). The
  Show 5 1st and 2nd gen, the Show 8 1st gen and the Spot draw on their Mali-T720 and the Skylight on
  its Mali-G52, as the Show 8 2nd gen already did, so animated screens take much less of the
  processor; the clock on big screens is drawn again only when something on it changes; "stop" is
  heard over a loud reply at a normal voice
  ([#901](https://github.com/HuskerMinion/techo5/issues/901)); Confirm wake works on servers slower
  than a Pi 5 ([#795](https://github.com/HuskerMinion/techo5/issues/795)); the Skylight's volume
  buttons work; and a new boot image, flashed by hand, stops the hourly restarts on some 1st gen
  Show 5 units ([#917](https://github.com/HuskerMinion/techo5/issues/917)).
- 🧩 **Add-ons that follow the device** (v1.6.65, spot-v1.4.65). With `device1`, an add-on can
  follow voice turns, buttons, the device's state and the alarms, each behind its own consent line
  ([#882](https://github.com/HuskerMinion/techo5/issues/882)); pages can take the whole screen or stay
  out of the drawer ([#886](https://github.com/HuskerMinion/techo5/issues/886),
  [#887](https://github.com/HuskerMinion/techo5/issues/887)); turn looks style their words and can lie
  over the page, with the Show's listening light always on top
  ([#876](https://github.com/HuskerMinion/techo5/issues/876)); drawn graphs follow their rows and
  colors and calm skies move a little ([#877](https://github.com/HuskerMinion/techo5/issues/877));
  Home Assistant can change an alarm in place
  ([#881](https://github.com/HuskerMinion/techo5/issues/881)); and the installers put the TECHO5 logo
  at power-on on every screen model.
- 🔊 **Clearer voice replies, and the Echo Dot 4th gen** (v1.6.64, dot-v1.0.91). Replies and
  announcements play at the sound card's 48 kHz instead of Home Assistant's 16 kHz
  ([#858](https://github.com/HuskerMinion/techo5/issues/858)); "stop" stops Music Assistant too
  ([#868](https://github.com/HuskerMinion/techo5/pull/868)); the Echo Dot 4th gen installs from stock
  Fire OS in one run ([TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-dot-4th-gen)); and
  the Panel plays videos sent to it ([#848](https://github.com/HuskerMinion/techo5/pull/848)).
- 📚 **Network libraries and Turn screen looks for add-ons** (v1.6.63). A share on your network (SMB),
  added once under System > Libraries, that add-ons such as Games can read; and add-ons can bring their
  own look for voice turns, on the screen or the Dots' light ring.
- ⏱️ **A Stop button for Home Assistant voice timers, a 24-hour Weather clock, plain SIP calls that
  ring** (v1.6.62).
- 🖥️ **Add-ons that hold or take over the screen, and the Lenovo ThinkSmart View** (v1.6.58, v1.6.59).
  An add-on's page can stay up while Home Assistant asks, or run full screen (the Browser add-on's
  YouTube TV app, the Games add-on); and an installer for Lenovo's ThinkSmart View desk display.
- 🏨 **Hotel Wi-Fi sign-in, and the setup page in 13 languages** (v1.6.57). A device can bring up its own
  hotspot so a phone can get through a hotel's or a guest network's sign-in page for it.
- 🥐 **The Echo Dot 5th gen** (dot-v1.0.86 and on), installed with firebreak, with updates from Home
  Assistant and an optional TECHO5-only mode.
- 💾 **About 95% fewer writes to the built-in storage, and add-ons from the setup page** (v1.6.53). Measured
  on an Echo Show 8 2nd gen, the device went from about 770 MB written a day to about 35 MB: Bluetooth's
  cache of nearby names lives in memory, the log is saved every few minutes (and at once on a warning),
  the journal commits once a minute, and wake clips bound for a trainer wait in memory. At the old rate
  a cheap eMMC could wear out in a few years; at the new one, even by a pessimistic guess, it should
  outlast the rest of the device by decades. The setup page has an Add-ons card: a signed list, a warning before
  every install, each add-on run as its own user ([docs/setup.md](setup.md#add-ons)). The first
  listing, the [Plex player](https://github.com/HuskerMinion/techo5-plex), is installed from it once its
  next release is listed; until then it is installed by hand.
- 📞 **Call by wake word, Hang up bar, repeating alarms** (v1.6.28). A wake word can call a phone book
  contact ([#463](https://github.com/HuskerMinion/techo5/pull/463)), calls can keep the page on screen
  with a Hang up bar ([#459](https://github.com/HuskerMinion/techo5/pull/459)), and the Set an alarm
  blueprint understands repeating days ([#461](https://github.com/HuskerMinion/techo5/pull/461)).
- 🎙️ **External microphone processing and custom screens** (v1.6.27). An interface for a separately
  installed audio processing helper, off unless you choose External
  ([#407](https://github.com/HuskerMinion/techo5/pull/407), [docs/external-asp.md](external-asp.md)).
  Other boards can add their own full-screen pages and show one when idle
  ([#447](https://github.com/HuskerMinion/techo5/pull/447)). AirPlay 2 works on the Show 8 2nd gen
  ([techo5-athena #5](https://github.com/HuskerMinion/techo5-athena/issues/5)).
- 🎶 **Snapcast, your own Headscale and a dark nursery** (v1.6.26). Every device can be a
  [Snapcast](https://github.com/snapcast/snapcast) client, in step with the house's other Snapcast
  speakers ([#406](https://github.com/HuskerMinion/techo5/pull/406)). Tailscale can join a
  [Headscale](https://headscale.net) server you run instead of Tailscale's, from the setup page or the
  `headscale_login` action ([docs/tailscale.md](tailscale.md#your-own-headscale)). **Baby monitor
  light** turns the listening mark down to its dimmest or off, for a nursery kept dark
  ([#448](https://github.com/HuskerMinion/techo5/issues/448)).
- 📝 **To-do lists, a baby monitor and your own sounds** (v1.6.23). With echo cancellation on, you can
  speak right after the wake word, without waiting for the sound. A **To-do** tab in the drawer shows
  Home Assistant's to-do and shopping lists on the Show, the Skylight and the Panel. A private link
  plays the room's sound live in a phone's browser (**Baby monitor**, off until you turn it on), and the
  wake, volume, button, Bluetooth and Drop In sounds can be your own. **Voice volume** and **Call volume**
  sit beside the music volume, and the assistant's replies can play on another speaker. Pop-ups can be
  large or huge for reading across a room ([#396](https://github.com/HuskerMinion/techo5/issues/396)), the night clock can keep Next up
  ([#397](https://github.com/HuskerMinion/techo5/issues/397)), and a fan on a drawn dashboard opens speed, direction and presets on a long
  press ([#410](https://github.com/HuskerMinion/techo5/issues/410)). The Echo Dot and Echo 2nd gen get a ring that follows the music, and
  all of them a **Clearer speech** switch. Bluetooth devices such as Hue bulbs can be paired through the
  proxy ([#398](https://github.com/HuskerMinion/techo5/issues/398)), the Show 8 2nd gen uses the ondemand CPU governor
  ([#413](https://github.com/HuskerMinion/techo5/issues/413)), and the installers try a failed download again
  ([#393](https://github.com/HuskerMinion/techo5/issues/393)).
- 🌧️ **Rain on the glass, and a news update by voice** (v1.6.22). Rain on the weather page and
  the weather art gathers on the glass and runs down, and lightning strikes at random with a new bolt
  each time. The direct assistant plays a news update when asked. **Wi-Fi quiet hours** keeps the device
  off the Wi-Fi at night ([#391](https://github.com/HuskerMinion/techo5/pull/391)), and a repeating alarm
  can skip one morning from its wake-up light ([#360](https://github.com/HuskerMinion/techo5/pull/360)).
- 📊 **Wake scores, a privacy switch and new diagnostics** (v1.6.21). Voice request events carry
  the wake word's score and why a request was canceled ([#381](https://github.com/HuskerMinion/techo5/issues/381)),
  and **Send voice text** keeps what you say out of Home Assistant
  ([#383](https://github.com/HuskerMinion/techo5/issues/383)). New sensors show CPU usage, wake word load and
  the last boot reason ([#386](https://github.com/HuskerMinion/techo5/issues/386)). The Show 8 2nd gen gets an
  opt-in boot layer that falls back to the other slot by itself ([#340](https://github.com/HuskerMinion/techo5/pull/340)).
- ⏸️ **A longer pause before the device stops listening** (v1.6.20). **End of speech pause** sets how long
  a pause ends what you say, from 0.6 to 2 seconds, for anyone who stops to think mid-sentence
  ([#374](https://github.com/HuskerMinion/techo5/pull/374)). Clearing Music Assistant's queue now clears
  Now Playing at once ([#150](https://github.com/HuskerMinion/techo5/issues/150)), and a Tessera "go to page"
  tile opens its page ([#376](https://github.com/HuskerMinion/techo5/issues/376)).
- 👏 **A stricter clap, and "Alexa, stop" over a ring** (v1.6.19). **Clap sensitivity** adds a Strict
  choice for a room where a desk passes for a double clap, and the clap event carries what it measured
  ([#373](https://github.com/HuskerMinion/techo5/issues/373)). A wake word nearly heard over a ringing
  timer pauses the ring for the second try ([#372](https://github.com/HuskerMinion/techo5/issues/372)),
  and smaller **Calendar chips** fit a long list of calendars ([#371](https://github.com/HuskerMinion/techo5/pull/371)).
- 🌍 **Galician, and a Monday week** (v1.6.18). **Screen language** gains Galician, with its own voice
  words and dates ([#368](https://github.com/HuskerMinion/techo5/pull/368)), and Dutch for the labels
  and buttons ([#365](https://github.com/HuskerMinion/techo5/pull/365)). A **Week starts Monday** calendar
  switch, off by default ([#369](https://github.com/HuskerMinion/techo5/issues/369)), and a wake word
  threshold of its own for while the speaker plays ([#367](https://github.com/HuskerMinion/techo5/pull/367)).
- 🔠 **Text size and a dashboard layout** (v1.6.17). A **Text size** setting draws every word on the
  screen from 70% to 125% ([#363](https://github.com/HuskerMinion/techo5/pull/363)), and **Brightness**
  steps down to 5% for a dark room ([#362](https://github.com/HuskerMinion/techo5/pull/362)). Drawn
  dashboards wrap long tile names ([#357](https://github.com/HuskerMinion/techo5/pull/357)), show a
  dimmer's level as a bar ([#358](https://github.com/HuskerMinion/techo5/pull/358)), offer a *Name below*
  tile layout, and drop the room from a name under its room's heading. AirPlay 2 over IPv6 now really
  plays ([#343](https://github.com/HuskerMinion/techo5/issues/343)), and a third Show 8 2nd gen screen is
  tested ([#361](https://github.com/HuskerMinion/techo5/issues/361)).
- 🎙️ **Record takes of a word** (v1.6.16). The setup page can record takes of a wake word on the device's
  own microphones, after a press at the device, and hand them over as a zip for training
  ([#315](https://github.com/HuskerMinion/techo5/pull/315)). AirPlay 2 plays from a Mac or iPhone that
  connects over IPv6 ([#343](https://github.com/HuskerMinion/techo5/issues/343)), Now Playing goes once
  Music Assistant's queue is emptied ([#150](https://github.com/HuskerMinion/techo5/issues/150)), and
  more of the screen follows **Screen language**, with a [translation status page](translating.md).
- 🌍 **French and Turkish on the screen** (v1.6.15). **Screen language** gains French
  ([#346](https://github.com/HuskerMinion/techo5/pull/346)) and Turkish
  ([#349](https://github.com/HuskerMinion/techo5/pull/349)). Every alarm can be turned off at once for a
  trip, and Home Assistant gets a Next scheduled alarm sensor
  ([#350](https://github.com/HuskerMinion/techo5/discussions/350)). A wake word sent from the setup page
  scores on the features it was trained on ([#352](https://github.com/HuskerMinion/techo5/issues/352)).
- 📖 **Long answers page along with the voice** (v1.6.14). An Assist answer too long for the screen
  is shown a page at a time, turning as the voice reads it, on the Show and the Spot
  ([#333](https://github.com/HuskerMinion/techo5/discussions/333)). The glance chips under the clock
  can keep one size ([#332](https://github.com/HuskerMinion/techo5/issues/332)), and a second AirPlay
  sender can take over from the first ([#334](https://github.com/HuskerMinion/techo5/issues/334)).
- 🌍 **German, Spanish and Italian on the screen** (v1.6.13). **Screen language** gains German
  ([#322](https://github.com/HuskerMinion/techo5/pull/322)), Spanish
  ([#327](https://github.com/HuskerMinion/techo5/pull/327)) and a first Italian draft
  ([#310](https://github.com/HuskerMinion/techo5/issues/310)), and the PIN pad and alarm editor follow
  the language too. The 2nd gen Show 8's camera pages and stream use its hardware JPEG encoder
  ([#320](https://github.com/HuskerMinion/techo5/pull/320),
  [#321](https://github.com/HuskerMinion/techo5/pull/321)), and calls can switch to WebRTC's echo
  canceller for their length ([#331](https://github.com/HuskerMinion/techo5/pull/331)).
- 📡 **The Panel is a Bluetooth proxy, and AirPlay can set the volume** (v1.6.12). On TECHO5 Panel,
  Android's Bluetooth now feeds Home Assistant's Bluetooth proxy, with one active connection lent
  through it ([#278](https://github.com/HuskerMinion/techo5/pull/278)); the Panel app also bridges the
  front camera and, on the JBL Link View, the raw microphone. On the Echos, **AirPlay sets the volume**
  makes an iPhone's or Mac's AirPlay slider the device's own volume
  ([#312](https://github.com/HuskerMinion/techo5/issues/312)), and Home Assistant can turn an alarm
  off and back on without deleting it (`alarm_turn_off` / `alarm_turn_on`,
  [#317](https://github.com/HuskerMinion/techo5/issues/317)).
- 🖥️ **The 2nd gen Show 8 draws its screen on its GPU** (v1.6.11). The Show 8 2nd gen's
  Mali GPU now draws the panel, which leaves the cores free, and an **Adaptive backlight** switch
  turns the backlight down on dark screens and draws the pixels brighter by as much, so the screen
  looks the same for less light
  ([#308](https://github.com/HuskerMinion/techo5/pull/308)). Its camera no longer hangs on a
  picture too big for the encoder's buffer ([#309](https://github.com/HuskerMinion/techo5/pull/309)).
  Also in v1.6.11: the **Bluetooth Secure Connections** switch now really reaches the controller
  ([#183](https://github.com/HuskerMinion/techo5/issues/183)), and the installers say when a unit
  restarts partway, what was erased and how to finish by hand.
- 🎚️ **Wake word scores, and wakesmith for words of your own** (v1.6.10). The setup page shows
  each wake word's score as it comes, so you can see how close a word gets in your room and pick a
  threshold that fits ([#314](https://github.com/HuskerMinion/techo5/pull/314)). To train a word
  of your own, [wakesmith](https://github.com/HuskerMinion/wakesmith) does it on your own computer
  from synthetic speech plus real voices: takes you record in the browser and the clips your devices
  kept. [Training a wake word](training-wake-word.md)
- 🎵 **Now Playing follows several players** (v1.6.10). Pick more than one media player, and the
  screen shows whichever is playing. Also in v1.6.10: the 2nd gen Show 8's JD9365 backlight comes
  back from off ([#253](https://github.com/HuskerMinion/techo5/issues/253)), reminders speak on a
  Home Assistant that isn't in English ([#294](https://github.com/HuskerMinion/techo5/issues/294)),
  and Bluetooth proxy connections need an API encryption key.
- 🇯🇵 **Japanese, Louder speech and Dim after idle** (v1.6.9). The screen in Japanese
  ([#270](https://github.com/HuskerMinion/techo5/pull/270)), AirPlay 2 groups that play in step
  ([#311](https://github.com/HuskerMinion/techo5/pull/311)), a **Louder speech** switch for replies
  and announcements, **Dim after idle**, and four new skins.
- 🎵 **AirPlay 2 on every device** (v1.6.8). With the AirPlay switch on, an iPhone can group the
  device with other AirPlay 2 speakers, like a HomePod or a Sonos. The **AirPlay 2** switch keeps it
  to classic AirPlay if a group doesn't play in step. Its firewall ports are open only while the
  AirPlay 2 receiver runs.
- 🛰️ **NetBird** (v1.6.8). The other way, beside Tailscale, to keep a device in another house in
  your Home Assistant. No longer built in: it runs as tioan's add-on,
  [techo5-netbird](https://github.com/tioan/techo5-netbird). [docs/netbird.md](netbird.md)
- 📶 **Also in v1.6.8.** Home Assistant can connect to Bluetooth devices through a Show, up to three
  at a time, with the new **Bluetooth proxy connections** switch
  ([#184](https://github.com/HuskerMinion/techo5/pull/184)). Weekend nights can have their own hours
  ([#305](https://github.com/HuskerMinion/techo5/issues/305)), and the Skylight's night clock now
  dims well below its old floor.
- 🌐 **Reach a device from away** (v1.6.7). An Echo Show, Echo Spot or Skylight can join your
  Tailscale network, so a device in another house stays in your own Home Assistant, and its setup page
  can be opened from afar with Remote setup. Off until you give it a key; over the tailnet only Home
  Assistant's encrypted connection, the setup page while Remote setup is on, and SSH when it's on get
  in. [docs/tailscale.md](tailscale.md)
- 🆕 **The Skylight Calendar 15** (v1.3.0). Not an Echo: the 15-inch wall calendar (150-CAL) runs
  TECHO5 on its own 64-bit mainline Linux kernel. Touch, the calendar, photos, dashboards, music and
  the radio, Bluetooth, the light sensor and the clock work. It has no microphone, so there's no wake
  word or voice, and no phone calls or intercom. One command installs it over adb from its stock
  firmware, after a full backup of the unit; it has been tried on one unit. Install:
  [docs/install-skylight.md](install-skylight.md)
- 📱 **TECHO5 on a tablet, no unlock** (v1.3.0). TECHO5 Panel is an Android app with the same daemon
  inside: Home Assistant adds it like an Echo, with the same wake words, screens, timers, alarms,
  intercom and announcements. No unlock and no root, on tablets and the Meta Portal. Tested on a Fire
  HD 8 (10th gen), a Galaxy Tab S6 Lite and a Meta Portal (2nd gen); other Android 8.0+ tablets may
  work. [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel), [docs/panel.md](panel.md)
- 🗣️ **Also in v1.3.0.** Nearest device answers is now on by default, also on devices where it had
  been turned off. The Show 8 (both generations) draws some controls larger to fit its screen. The
  Show 8 2nd gen's kernel now picks its screen from the name the bootloader passes, so a unit
  installed with `--force-panel` gets its own screen's driver with the kernel update (ten screens
  known; only the BOE ILI9881C one tried on a unit; three tried since v1.6.17).
- 📷 **The Echo Show 8 2nd gen's camera works** (v1.2.24). Live on its own screen, a Home Assistant
  camera, and everything else the other Shows do with theirs (presence, person detection, gestures,
  your recorder). It's off while the device is muted or the shutter is closed. It comes with a new
  kernel, which the device installs on its own as a trial and puts back if it doesn't come up right.
  Also: a **Bluetooth Secure Connections** switch for phones that pair and then drop a second later
  ([#183](https://github.com/HuskerMinion/techo5/issues/183)); on the Dot, AirPlay recovers when it
  stops showing up after the first use
  ([techo5-dot#14](https://github.com/HuskerMinion/techo5-dot/issues/14)); and the camera's
  `/camera.jpg` and `/camera.mjpeg` pages now ask for the camera password and light the green dot
  while they're watched. **If something reads those pages with no password today** (a Home Assistant
  Generic Camera, a recorder), set a camera password and give it to that with Digest authentication,
  or it stops getting pictures. [docs/setup.md](setup.md#4-cameras)
- 📅 **A calendar for the wall** (v1.2.23). The calendar's new look: a day and a week on their hours,
  a cleaner month, Coming up with each day's weather, event icons, countdowns, a filter for which
  calendars a screen shows, and the next event at the foot of the clock, each with its own switch
  under Settings > Display > Calendar. The screen can stay on when you say "lights off" in its room
  ([#179](https://github.com/HuskerMinion/techo5/issues/179)), light themes work over a photo, and
  the Show's music buttons are drawn like the rest of its buttons
  ([#173](https://github.com/HuskerMinion/techo5/issues/173)). Music Assistant finds a device it
  reaches by address again after the device restarts
  ([#182](https://github.com/HuskerMinion/techo5/issues/182)), a radio favorite Home Assistant didn't
  start says why on the screen ([#174](https://github.com/HuskerMinion/techo5/issues/174)), a
  slideshow folder set again is read again at once
  ([#180](https://github.com/HuskerMinion/techo5/issues/180)), and the log says why the ambient noise
  sensor has no reading ([#178](https://github.com/HuskerMinion/techo5/issues/178)). Thanks to
  [@christianschmidt](https://github.com/christianschmidt) and [@tibole](https://github.com/tibole).
  [docs/setup.md](setup.md#calendar)
- 🔗 **Settings that follow you, a realtime voice, and a camera that knows a person** (v1.2.22).
  Pick a setting on the setup page and tick the other devices that should keep it in step: each one
  agrees first, and a device that was off catches up when it's back. A wake word can be answered by a
  speech-to-speech model at OpenAI, xAI or Gemini (it sends your voice to them, and they bill for it;
  off until you choose it, with a daily limit). With presence detection on, a Show or Spot can tell a
  person from anything else that moves, on the device.
- 🎥 **Your Echo as a camera for your recorder, and cameras by the grid** (v1.2.21). A Show or Spot can
  serve its own camera to Frigate or any NVR over RTSP and ONVIF, with a login and a green dot on the
  screen while it's watched; the Show shows up to six cameras at once, and go2rtc's streams join the
  list. Off until you turn them on.
- 🗣️ **The nearest Echo answers, and more you can run from home** (v1.2.21). With several devices in
  earshot, only the one that heard you best answers. Thermostats open their controls in Drawn mode
  ([#170](https://github.com/HuskerMinion/techo5/issues/170)); settings save to a file and restore;
  a signed remote API and live logs; timers pause and take extra time from Home Assistant; and an
  event on two calendars shows once. Thanks to [@remylpat](https://github.com/remylpat), and to
  [@wonderslug](https://github.com/wonderslug) for the Echo 2nd gen's own speaker tuning
  ([#169](https://github.com/HuskerMinion/techo5/pull/169)).
- 🔊 **The Echo 2nd gen** (dot-v1.0.19). The 2017 Echo (`radar`) runs TECHO5 Dot: the same release,
  installer and daemon as the Dot, with its own amplifier, the speaker filters from the unit itself and
  its own Bluetooth kernel. Its USB is only inside the case:
  [install steps](https://github.com/HuskerMinion/techo5-dot#echo-2nd-gen).
- 🌄 **Light only alarms, and a night that's easier to live with** (v1.2.20). An alarm can be a
  wake-up light with no sound ([#164](https://github.com/HuskerMinion/techo5/issues/164)), a tap can
  lift the night light on the Show ([#163](https://github.com/HuskerMinion/techo5/issues/163)), and the
  Spot's night clock comes sooner and goes dimmer
  ([techo5-spot#7](https://github.com/HuskerMinion/techo5-spot/issues/7)). Thanks to
  [@kevin909867](https://github.com/kevin909867) and [@paolofaz](https://github.com/paolofaz).
- ⚡ **The Show 8 2nd gen at full speed** (v1.2.19). Its kernel now scales the CPUs up to 1.99 GHz
  instead of leaving them at the bootloader's 1.1 to 1.2 GHz: about 55% faster on one core and 60% on
  all eight, ahead of a Raspberry Pi 5 on all cores, with temperature control. The kernel comes over
  the air from Home Assistant like any update. Numbers:
  [TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena#speed)
- 🌅 **A wake-up light that stays on, and sounds and wake words of your own** (v1.2.19). The light
  holds at full between close alarms and through a snooze ([#161](https://github.com/HuskerMinion/techo5/issues/161)),
  and the setup page takes your own sounds and wake word models ([#160](https://github.com/HuskerMinion/techo5/issues/160)).
  Thanks to [@7rozen7ear](https://github.com/7rozen7ear).
- 🆕 **The Echo Show 8 2nd gen** (v1.2.16). TECHO5 now runs on the 2021 Show 8 (`athena`), on its own
  64-bit mainline Linux kernel: the first OS other than Fire OS on it. Screen, touch, all four mics,
  the speaker, Bluetooth, Wi-Fi and the light sensor work. The story and the board:
  [TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena). Install:
  [docs/install-athena.md](install-athena.md)
- 🌙 **The night clock on the Spot** (spot-v1.1.14). The Spot can show the Show's dim red night clock
  at night, or turn its screen off, instead of only dimming.
- 🔊 **Speaker gain** (v1.2.15, Show 5 units with the TAS5805M amp; also the Show 8 2nd gen and the
  Dot). Up to +6 dB more, kept across restarts. Thanks to
  [@OneWithNoFace](https://github.com/OneWithNoFace).
- 📱 **Your phone plays to the device** (v1.2.11 to v1.2.15). Pair a phone and play to the Show, Spot
  or Dot over Bluetooth; pause and play on either side reach the other. Thanks to
  [@tibole](https://github.com/tibole).
- ✋ **Cancel request** (v1.2.14). A button in Home Assistant ends a request that's running, at any
  step. Thanks to [@tibole](https://github.com/tibole).

<table>
<tr>
<td width="50%"><a href="screenshots/show8/dashboard-drawn.png"><img src="screenshots/show8/dashboard-drawn.png" alt="A dashboard drawn by the Echo Show 8 itself: tiles for a lamp, a fan, a scene, a porch light, a lock, the heat and the weather"></a></td>
<td width="50%"><a href="screenshots/show8/dashboard-streamed.png"><img src="screenshots/show8/dashboard-streamed.png" alt="The same dashboard streamed to the Echo Show 8 exactly as Home Assistant draws it, with a five-day forecast"></a></td>
</tr>
<tr>
<td><strong>Drawn on the device</strong>: instant, no server</td>
<td><strong>Streamed</strong>: exactly as Home Assistant draws it</td>
</tr>
</table>

**Home Assistant dashboards on the screen** (v0.9.0). The Echo Show and the Echo Spot can show a
dashboard as a page you swipe in from the left edge of the clock (on the Spot, from the ring menu),
or in place of the clock when nothing else is on the screen. There are two ways, picked per device in
Home Assistant:

- **Drawn on the device.** The device reads the dashboard's cards and draws them itself, in your
  theme's colors: tiles you can tap or slide for brightness, position and temperature, rows with
  switches, graphs, gauges, pictures and more. Taps are instant and nothing else is needed. With no
  dashboard picked, it builds a Rooms dashboard from your Home Assistant areas.
- **Streamed.** [dashcast](../dashcast/README.md), a small server that runs next to Home Assistant
  (a Docker image for PCs and Raspberry Pis), opens the dashboard in a headless browser and sends the
  screen only what changes, encrypted with a key of your choosing. It looks exactly as Home Assistant
  draws it, custom cards included, and it can show built-in pages like Energy and History.

For a Show on a wall, a tap on the clock can open the dashboard, a few tiles can fill the whole
screen, and the clock comes back on its own after the time you choose.

Which to use, how to set it up and what each can do: **[docs/dashboards.md](dashboards.md)**.

<table>
<tr>
<td width="50%"><a href="screenshots/now-playing-cover.png"><img src="screenshots/now-playing-cover.png" alt="Now playing from Music Assistant, with the album's cover behind the song"></a></td>
<td width="50%"><a href="screenshots/spot/now-playing-cover.png"><img src="screenshots/spot/now-playing-cover.png" alt="Now playing on the Echo Spot, with the album cover in a circle" width="300"></a></td>
</tr>
<tr>
<td colspan="2"><strong>Cover art for Music Assistant</strong> (v0.8.13). Music from Music Assistant, your own library included, now shows its album cover on the now-playing screen, the way radio stations already did. Music Assistant sends the picture itself, so there's nothing to set up. On the Spot it sits in a circle over the song.</td>
</tr>
</table>

- 💬 **Notifications from Home Assistant** (v1.2.7). An automation can put a notification on the
  screen: a title and a few lines, or its words over a picture, such as a doorbell's camera. It can
  chime and be read aloud, and Home Assistant gets an event when it is tapped or its time runs out. A
  Dot chimes and speaks. Thanks to [@wonderslug](https://github.com/wonderslug).
  [docs/actions.md](actions.md#show-a-notification)
- 🎶 **What's playing, in Home Assistant** (v1.2.7). New sensors say what the device plays: the
  source, title, artist, album and whether it is playing or paused, for AirPlay, Spotify, DLNA, Music
  Assistant, a phone over Bluetooth and the radio. Thanks to [@maxvaega](https://github.com/maxvaega).
  [docs/setup.md](setup.md#5-music)
- 🎚️ **Spotify's slider follows the device** (v1.2.7, not tested on a device yet). The Spotify app's
  volume slider and the device's volume are one: the slider sets the device, and the buttons, Home
  Assistant and night volume move the slider. If you use Spotify Connect, open an issue to say whether
  it works for you. [docs/setup.md](setup.md#5-music)
- 🔤 **Fonts, and fonts of your own** (v1.2.7). The Show and the Spot can draw their words in one of
  nine other fonts instead of Go. A font file of your own fills in what those fonts lack, such as
  Korean, Chinese or Japanese song titles. [docs/setup.md](setup.md#fonts-of-your-own)
- 📍 **A fixed network address** (v1.2.7, Show and Spot). Set on the screen, the setup page or from
  Home Assistant. A new address is tried before it is kept. Thanks to
  [@mawi13](https://github.com/mawi13). [docs/setup.md](setup.md#9-a-fixed-address)
- 🎥 **Live camera video** (v1.2.7, off by default). With **Live camera video** on, a camera Home
  Assistant can stream shows as live video, with its sound, decoded on the device instead of
  snapshots. On the Show a camera's own RTSP address can be used for its picture and sound too, for
  less delay. Thanks to [@mawi13](https://github.com/mawi13).
  [docs/setup.md](setup.md#4-cameras)
- 🌧️ **Rain sounds by voice** (v1.2.7). A ready-made automation plays a free online rain stream on
  the device that heard "play the sounds of rain".
  [docs/actions.md](actions.md#play-rain-sounds-by-voice)
- 🔔 **A doorbell chime for Reolink doorbells** (v1.2.5). With the doorbell on a Reolink Home Hub or
  NVR, a press rings a classic three-tone door chime and puts its camera up on a Show or Spot, with no
  Home Assistant needed. [docs/setup.md](setup.md#a-doorbell)
- 🔊 **Fuller sound** (v1.0.0). Music no longer sounds flat or dips when the bass hits: the volume
  now goes in front of the speaker's own tuning, as on Amazon's software, so the limiter only works
  near the top of the dial. Every volume step is as loud as it was. On every Echo.
- 🖼️ **A Show on the wall** (v1.0.0). A tap on the clock can open the dashboard instead of Assist, a
  few dashboard tiles can fill the whole screen, and a dashboard you opened goes back to the clock
  after the time you choose. All of it can be set from the setup page.
  [docs/dashboards.md](dashboards.md)
- 🌍 **The clock in your language** (v1.0.0). With Screen language set to German, Spanish, French,
  Italian, Dutch, Portuguese or Russian, the clock's date, the forecast and the weather are
  written in it.
  [docs/setup.md](setup.md#clock-and-home-screen)
- 🎶 **Now playing follows another speaker, and lyrics** (v1.0.0). Now playing can follow another of
  Home Assistant's players, a Sonos in the same room say: its song and cover show while the device
  plays nothing of its own, and the buttons control it. A Lyrics switch (off by default) shows the
  words in time with the music, from the free LRCLIB database, for Music Assistant, DLNA and followed
  players. [docs/setup.md](setup.md#5-music)
- 👀 **Presence detection** (v1.0.0). The Show's and the Spot's camera can notice somebody near: a
  Motion sensor for Home Assistant, and the screen goes out when the room has been empty a while and
  comes back as you walk up. On the device only, nothing kept; off by default.
  [docs/setup.md](setup.md#presence-and-gestures)
- ✋ **Cover the camera to stop an alarm** (v1.0.0). With Gestures on, a palm over the
  camera stops a ringing alarm or timer and sends Home Assistant an event. Off by default.
  [docs/setup.md](setup.md#presence-and-gestures)
- 🔒 **A settings lock** (v1.0.0). Set a PIN and the Show and the Spot ask for it before their
  settings change; alarms, the volume, the brightness and everything else in daily use keep working
  for guests and kids. Off by default.
  [docs/setup.md](setup.md#8-settings-lock)
- 📡 **DLNA, and FLAC** (v1.0.0). Every device can be a DLNA speaker that music apps and servers play
  to (BubbleUPnP, Jellyfin, Plex, a NAS), off until you turn it on. Streams in FLAC now play on the
  device too, alongside MP3 and WAV. [docs/setup.md](setup.md#5-music)
- 📲 **AirPlay and Spotify Connect** (v0.9.25). Every device but the Panel app can be a speaker other
  apps play to (the Spot since v1.6.8), under the device's own name: AirPlay from an iPhone, iPad or Mac, and Spotify Connect
  from the Spotify app (Premium). Both are off until you turn them on, on the screen, the setup page
  or in Home Assistant, and what they play shows as now playing. Since v1.2.7 the Spotify app's
  slider follows the device's volume, and the device follows the slider. If something does not work,
  open an issue.
  [docs/setup.md](setup.md#5-music)
- 🛡️ **A firewall on Wi-Fi** (v0.9.25). The Show and the Spot now take nothing in over Wi-Fi but what
  they serve, as the Dot already did.
- ⚙️ **Settings that are easier to find** (v0.9.25). The long settings cards are grouped under
  headings, with what is changed most at the top, and the setup page opens Sound & Voice with the
  volume, wake word, quiet hours and do not disturb. The Spot's screen and the setup page also offer
  the Audio output choice, for a device with a headphone jack.
- 🚪 **Talk through cameras** (v0.9.24): answer the door from another room, straight to a camera's
  own speaker. [docs/setup.md](setup.md#talking-through-a-camera)
- 🗣️ **It stops listening when you stop talking** (v0.8.14). After the wake word, the device hears
  you finish and ends the turn itself, instead of waiting for Home Assistant. With a TV or other
  voices in the room, that used to mean 10 to 15 seconds of listening, or a turn that timed out and
  did nothing. A switch per device, *End of speech on the device*, puts it back the old way.
- 🌙 **A night light** (v0.8.12, v0.8.13). Night hours can dim the screen to a faint glow instead of
  turning it off, and the first touch only brings it up. Music playing at night no longer keeps it
  bright, and *Night light brightness* (1 to 10) in Home Assistant sets the glow.
  [Screenshot](screenshots/night-light.png)
- 🎵 **Music that behaves** (v0.8.9 to v0.8.13). A mini player strip over the clock with its own
  controls, Done and a favorite star on the now-playing page, pause and play that keep your place
  with Music Assistant, and answers and announcements that play over the music, ducked, instead of
  stopping it. Two ways a device could end up saying "Playing" in silence are fixed.
  [Screenshot](screenshots/now-playing-strip.png)
- ⏰ **Alarms and reminders** (v0.8.1 onward). An alarm or reminder can ring once on a particular
  day, each alarm can choose its own wake light, and reminders can be set by voice ("remind me
  every Wednesday at 8 to take the trash out") with the automation in
  [docs/actions.md](actions.md#stop-a-ring-and-set-reminders-by-voice).
  [Screenshot](screenshots/alarm-editor.png)
- 🔁 **A Restart button** in Home Assistant for every device (v0.8.13): restarts the TECHO5 software
  the way an update does, for when something is stuck and you'd rather not unplug it.
- 🌧️ **Sleep sounds** (v0.8.14). "Play the sounds of rain" no longer brings up the forecast, and a
  sound file served by Home Assistant shows its own name on the now-playing page. The sound comes
  from Home Assistant: a ready-made automation is in
  [docs/actions.md](actions.md#play-rain-sounds-by-voice).
- 🎙️ **More by voice**, with ready-made Home Assistant automations in
  [docs/actions.md](actions.md#set-cancel-and-list-alarms-and-change-the-volume-by-voice):
  set, cancel and list alarms ("cancel the 6 AM alarm", "what alarms do I have"), and change the
  volume on the speaker you're talking to rather than every speaker in the room.
- 📺 **The Echo Show 8** (v0.8.0) runs the same software, laid out for its bigger screen.
  [Screenshots](screenshots/README.md#echo-show-8)

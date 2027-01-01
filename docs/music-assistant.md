# Playing music by voice with Music Assistant

This is for an Echo that answers through Home Assistant. When you're done, you can say "play Norah Jones"
and it plays on the Echo you're talking to.

Does your Echo use a realtime voice instead? Then Home Assistant isn't involved. Skip to
[Give the Echo a token](#give-the-echo-a-token).

## What you'll need

- [Music Assistant](https://www.music-assistant.io/) running, with at least one music service or folder in it.
- Your Echo already in Home Assistant and answering you.

## Step 1: Check that music plays

Open Music Assistant and look for your Echo in the list of players. It shows up by itself, and there's no
code to enter. Play a song on it.

No sound, or no Echo in the list? Fix that first. See [the table below](#if-something-goes-wrong).

## Step 2: Add Music Assistant to Home Assistant

In Home Assistant, go to **Settings → Devices & services**. If Music Assistant isn't there, add it.

## Step 3: Find the right player

Your Echo now has two media players in Home Assistant:

| Player | What it's for |
| --- | --- |
| The one from TECHO5 | Playing a file, a link or an announcement you send to the Echo |
| The one from Music Assistant | Music, and finding a song by name |

They can have almost the same name. To find the right one, open **Music Assistant** under
**Settings → Devices & services** and pick your Echo from its devices.

Only the Music Assistant one can search for music, so that's the one your voice needs.

## Step 4: Give it a room and expose it

Do both for the Music Assistant player:

1. Open its device page, select the pencil and set the **Area** to the room the Echo is in.
2. Go to **Settings → Voice assistants → Expose** and make sure the player is on the list.

The Echo itself needs the same area. That's how Home Assistant knows which room you're talking from.

## Step 5: Try it

Say your wake word, then "play" and an artist. It plays the first thing Music Assistant finds.

## Give the Echo a token

You don't need this to ask for music through Home Assistant. You do need it for:

- music by voice with a realtime voice
- the [music library](dashboards.md#music-library) on the screen
- waking up to Music Assistant music

1. In Music Assistant, go to **Settings → Profile → Security**. Under **Long-lived access tokens**, select
   **Create new token** and copy it.
2. Open the Echo's [setup page](setup.md#the-setup-page) and go to **Sound → Music Assistant**.
3. Fill in **Address**, such as `http://192.168.1.20:8095`, and **Token (a long-lived one)**. Select **Save**.

Then look at the line that starts with **Now:**. It should say `connected`. If it says Music Assistant has no
player for this device, add the Echo to that user's allowed players in Music Assistant.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| It says no media player is exposed, or none is found in the room | Do step 4 again, for the Music Assistant player. The one from TECHO5 doesn't count. |
| It says more than one device matched | Several Music Assistant players in the room are exposed. Say which one, as in "play Norah Jones on *player name*", or expose only one of them. |
| It plays in another room | Check the area of the Echo and of its Music Assistant player. |
| It plays the wrong thing, or says an unexpected error occurred | Check what it heard. In **Settings → Voice assistants**, select the three dots next to your assistant, then **Debug**. |
| The Echo isn't in Music Assistant | Check that it's turned on: **Sendspin** on the Echo's page in Home Assistant, or **Music Assistant player** under **Settings → Sound** on a Show. The Echo and Music Assistant have to be on the same network. |
| Music Assistant has the player, but Home Assistant doesn't | Open the player's settings in Music Assistant and check that it's exposed to Home Assistant. |

Still stuck? Open a [discussion](https://github.com/HuskerMinion/techo5/discussions) and say which Echo you
have, what you said, and what it answered.

# Songs by voice, through Lavalink

With this server on your network, the voice assistant (Gemini realtime or the direct assistant) plays
music from YouTube Music: "play something chill", "metti Bohemian Rhapsody", "next song". The song
shows on the music page with its cover and time, and the pause, skip and stop controls work.

Lavalink by itself only sends audio to Discord. What lets the Echo hear it is the
[youtube-source](https://github.com/lavalink-devs/youtube-source) plugin's stream route, which
`application.yml` turns on. The Echo converts the audio with the ffmpeg already in its system.

## Run the server

On a computer or NAS that stays on, with Docker, from this folder:

    echo "LAVALINK_PASSWORD=choose-a-long-one" > .env
    docker compose up -d

The password goes over your network unencrypted: keep port 2333 on the home network only.

## Point the Echo at it

On Polar's setup page, in the sound settings, open **Lavalink**, write the address
(`http://192.168.1.20:2333`, with your server's) and the password, and save. The card should say it is
connected. While it is set up, songs come from it rather than from Music Assistant.

## When songs stop playing

YouTube changes often and the plugin follows it: set its latest version in `application.yml`, delete the
`plugins` volume and start again. If YouTube asks the server to sign in, see the plugin's notes on
OAuth.

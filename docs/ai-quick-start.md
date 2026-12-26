# Talking to an AI on your Echo

Out of the box, TECHO5 sends what you say to Home Assistant, and Home Assistant answers. That covers lights,
timers and simple questions. Add an AI, and you can ask for things in your own words and get real answers
to questions.

The AI lives in Home Assistant, not on the Echo. So you set it up once, and every TECHO5 device in the house
can use it.

## What you'll need

- A TECHO5 device that's already in Home Assistant. If yours isn't there yet, begin with
  [Getting started](getting-started.md).
- An administrator account in Home Assistant.
- An AI. That's an account with an AI company, or a computer at home that can run a model.

## Step 1: Pick your AI

| Way | Good for | Cost | Where your words go |
| --- | --- | --- | --- |
| Cloud AI in Home Assistant: Claude, ChatGPT or Gemini | Most people | You pay the company for what you use. Gemini has a free plan with limits | The text goes to that company |
| Your own model with [Ollama](https://ollama.com/) | Keeping it all at home | Your own computer and its power | They stay in your house |
| [Realtime voice](setup.md#realtime-voice): OpenAI, Grok or Gemini | Quick answers that sound like a conversation | You pay for audio, which adds up faster | Your voice goes to that company |

This guide covers the first two. Realtime voice is set up on the Echo's own setup page and has
[its own section](setup.md#realtime-voice).

A Claude or ChatGPT subscription isn't the same as an API key. Home Assistant needs the key, and it's billed
separately.

## Step 2: Add it to Home Assistant

Go to **Settings → Devices & services → Add integration** and pick yours:

- **Claude:** choose **Anthropic**. Get a key from the [Anthropic console](https://console.anthropic.com/settings/keys).
- **ChatGPT:** choose **OpenAI**. Get a key from [OpenAI](https://platform.openai.com/api-keys).
- **Gemini:** choose **Google Gemini**. Get a key from [Google AI Studio](https://aistudio.google.com/app/apikey).
  On the free plan, Google uses what you send to improve its products.
- **Ollama:** first [let other computers reach it](https://github.com/ollama/ollama/blob/main/docs/faq.mdx#how-can-i-expose-ollama-on-my-network).
  Then choose **Ollama** and enter its address, like `http://192.168.x.y:11434`. Select **Add conversation
  agent**, pick a model [that supports tools](https://ollama.com/search?c=tools), and tick **Device control**
  under **AI tools**.

If the company lets you set a monthly spending limit, set one now.

## Step 3: Choose what it can control

The AI only sees the devices you expose. Go to **Settings → Voice assistants → Expose** and look through the
list.

Home Assistant exposes many things by itself, garage doors included. Take off anything you don't want opened
by voice. A short list also makes answers faster and cheaper.

## Step 4: Make an assistant

1. Go to **Settings → Voice assistants** and select **Add assistant**.
2. Give it a name and pick your language.
3. Under **Conversation agent**, pick your AI.
4. Select **Agent settings** next to it. Under **AI tools**, tick **Device control** and nothing else. The
   **Home Assistant** set doesn't work from an Echo, and it stops Device control from working too.
5. In **Instructions**, tell it how to talk. For a speaker, something like this: `You are a voice assistant. Answer in one or two
   short sentences. Don't use lists, emoji or formatting.`
6. Leave **Prefer handling commands locally** on. Simple things like "turn off the kitchen lights" then stay
   quick and free, and the AI gets the rest.
7. Pick **Speech-to-text** and **Text-to-speech**. **Home Assistant Link**, the paid plan, has both. To keep your voice
   at home, install the **Whisper** and **Piper** apps in Home Assistant and pick those. Whisper needs a decent
   computer: Home Assistant's docs say about 8 seconds a request on a Raspberry Pi 4.
8. Select **Create**.

Try it before you touch the Echo. Select the three dots next to your new assistant, then **Start
conversation**, and ask it something.

## Step 5: Pick it on the Echo

In Home Assistant, open your Echo's device page. Under **Assistant**, choose the one you just made. Now say
your wake word and ask away.

Your Echo listens for two wake words, and each can have its own assistant. So you could keep "Alexa" for plain
Home Assistant and use "Hey Jarvis" for the AI. The second pair is on the same page. There's more in
[Two wake words, two assistants](setup.md#two-wake-words-two-assistants).

## Step 6: Keep the conversation going

If the AI asks you something, the Echo listens for your answer by itself. To ask your own follow-up without the
wake word, set **Follow-up time** on the Echo's assistant to about 5 seconds.

It's off until you do that. **Follow-ups in a row** sets how many times it listens again, and 0 means no limit.
Say "that's all" to end it.

## What leaves your house

The Echo listens for the wake word itself. What you say after that goes to your Home Assistant.

- **Cloud AI:** the company gets the text of what you said, your instructions, and the names and states of the
  devices you exposed. It doesn't get the audio.
- **Cloud speech-to-text:** that service gets the audio.
- **Whisper, Piper and Ollama at home:** nothing you say goes out.

An AI can also get things wrong, or sound sure when it isn't. Keep locks, alarms and garage doors off its list
unless you're fine with that.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| It does lights but can't answer questions | The Echo is still on the old assistant. Check step 5. |
| It answers questions but can't control anything | Tick **Device control** in the agent's settings, and check that the device is exposed. With Ollama, the model has to support tools. |
| It got your words wrong | That's speech-to-text, not the AI. In **Settings → Voice assistants**, select the three dots next to your assistant, then **Debug**, to see what it heard. |
| Answers are slow | The debug page shows how long each part took. Expose fewer devices, or try a smaller, faster model. |
| It gives up before a slow model answers | Raise **Max thinking time** on the Echo's assistant. It starts at 90 seconds. |
| It talks too long | Ask for one short sentence in the instructions. |
| It stopped answering one day | Look at your account with the AI company. You may be out of credit or over a limit. |

Still stuck? Open a [discussion](https://github.com/HuskerMinion/techo5/discussions) and say which AI, which
speech-to-text and which Echo you use. Leave out your keys.

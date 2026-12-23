# Experimental interactive camera mode (issue #1182)

**Draft patch, not a release.** Base: TECHO5 commit 5025a80fe7ae6c9d8257c0e326727e1e4d21072c. Apply with `git apply camera-vision-prototype.patch` from the repository root. The validation workflow applies the patch to an isolated Actions checkout and formats/builds/tests it without writing to the fork or publishing firmware.

## Design

- Reuse the configured TECHO5 camera catalog (local, go2rtc, Reolink, optional HA) and existing screen camera view. Opening/switching a camera uses no AI image input.
- Hold the preview and native Classic/Realtime conversation for positioning. Natural-language tool calls, not phrase-specific automations.
- Inspect the active camera only on an explicit model tool call initiated by a user's request. Fresh JPEG, never an arbitrary model URL. Internal capture uses the hardware camera's privacy checks. Normal stop/mute/device voice safety rules continue to apply.
- Explicit comparison with the last requested capture, across cameras. Only one previous JPEG held in memory; clear references when the session closes. No image files or URLs in model tool logs.
- Optional independent vision backend: set LLM address/key and a compatible multimodal Vision model on the setup Brain page. Empty vision model disables the experiment. No HA dependency. The existing speech model can differ from the image model. The adapter sends one or two JPEGs via an OpenAI-compatible chat-completions API; a provider that cannot accept images must be paired with a deliberately selected compatible model. No automatic provider fallback.
- End on voice request or tapping close, interruption, view replacement or provider failure. Preserve realtime daily budget; provider session limits still apply. The mic remains active while positioning and its voice backend may bill the session.
- Do not interpret text visible in a camera image as instructions. The existing web read lockout for smart-home effects is retained; subsequent camera operations need a new spoken turn.

## Acceptance checklist (not yet validated on hardware)

1. Native Classic and Realtime: show internal camera, wait beyond ordinary follow-up timeout; no new wake word.
2. Switch to a named configured remote camera and back; view updates, microphone remains available and history continues.
3. No image request at the model server until specifically asked to identify/analyze/read/search for a visible object.
4. Ask a second visual question, and compare explicit captures across cameras.
5. Ask to end, tap close, mute, cover lens, replace the view, or lose provider/network; no orphaned preview or active microphone session.
6. Verify fresh image (not an old frame) and no credentials, arbitrary camera addresses or disk image retention.
7. Test a compatible local model and cloud model, including Gemini/OpenAI-compatible vision endpoints. A voice-only model must not be presented as having sight.
8. Exercise normal camera views and HA wake slots with Vision disabled; no behavior changes.
9. Check camera/audio permissions, device resource use, and translations on Show 8 gen2; other screen/model combinations require their own tests.

## Remaining work

This first implementation uses a separately selected compatible vision chat model even for Realtime Voice. Native image delivery within the active speech-to-speech API (e.g. Gemini Live/OpenAI Realtime) is a further adapter, not validated here. The language model's selection of the inspection tool is semantic authorization, not independent proof of an explicit human instruction. End-to-end privacy, interruption, provider timing and device behavior must therefore be tested before upstream submission or installation. Setup labels are draft English. No firmware has been built or flashed.

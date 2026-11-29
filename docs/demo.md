# How the README demo was made

![Speaking a prompt into OpenCode, transcribed by codex-transcribe and pasted into the prompt box](assets/demo-opencode.gif)

The demo shows push-to-talk dictation into [OpenCode](https://opencode.ai), a coding agent with no built-in voice input. Every transcription in it is a **real run** through codex-transcribe. This page lists what is real and what was edited.

## What is real

1. A sentence was synthesized with [Piper](https://github.com/rhasspy/piper) (voice `en_US-ryan-high`) and played into a virtual PipeWire microphone. No real microphone or desktop audio was recorded.
2. A separate Voxtype 1.3.1 daemon recorded that microphone and sent the WAV to a local codex-transcribe server, which transcribed it through a ChatGPT account. The latency shown (about 1 s) is the value Voxtype logged for that request.
3. Voxtype pasted the transcript into OpenCode 2.4.2 with Ctrl+Shift+V, the same clipboard-paste path a normal Voxtype setup uses. The prompt was not submitted.
4. The screen was captured with `grim`, frame by frame.

Spoken input:

> Add rate limiting to the notes API. Sixty requests per minute per API key, return a Retry-After header, and write tests for it.

Pasted transcript:

> Add rate limiting to the notes API, 60 requests per minute per API key, return a retry-after header, and write tests for it.

## What was edited

- The status bar at the bottom (Listening, Transcribing, Transcribed in …) was drawn afterwards from the real audio waveform and the real event timestamps, because a GIF has no sound.
- Idle time before and after the dictation was trimmed. Nothing between speaking and pasting was cut or sped up.

## Recording setup

- Everything ran in a nested, headless Hyprland session so nothing was typed into a real desktop.
- OpenCode ran with an empty, isolated config and a throwaway demo repository (`~/notes-api`), so no accounts, models, or history are visible. "Big Pickle" is OpenCode's default free model.

## Notes

- OpenCode collapses pastes longer than 150 characters (or 3+ lines) into a `[Pasted ~N lines]` placeholder. The full text is still sent; it just isn't shown in the prompt box.
- Voxtype owns recording and pasting; codex-transcribe only provides the transcription HTTP endpoint.
- The ChatGPT endpoint is private and unofficial. Audio is uploaded to OpenAI; access, retention, and availability are controlled upstream.
- One recording is not evidence of recognition quality across voices, microphones, languages, or audio formats.

## Try it yourself

Follow the [Quick Start](../README.md#-quick-start), then the [Voxtype guide](voxtype.md).

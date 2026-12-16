# Codex Transcribe 🎙️

> **A free speech-to-text API powered by your ChatGPT account. Free ChatGPT accounts work too.**
> Self-hosted, drop-in compatible with the OpenAI Whisper API. No API credits, no per-minute billing.

[![Go Version](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![Docker Ready](https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker)](compose.yaml)
[![OpenAI Compatible](https://img.shields.io/badge/API-Whisper%20v1%20Compatible-412991?logo=openai)](#-api-usage--terminal-example)
[![Cost](https://img.shields.io/badge/Cost-%240%20per%20minute-10b981)](#-why-codex-transcribe)

![Speaking a prompt into OpenCode: the audio is transcribed by codex-transcribe in about a second and pasted into the prompt box](docs/assets/demo-opencode.gif)

<sub>Real run: a synthetic voice is played into a virtual mic, [Voxtype](docs/voxtype.md) sends it to codex-transcribe, and the transcript is pasted into [OpenCode](https://opencode.ai), which has no built-in voice input. The status bar is added in post. [How this demo was made](docs/demo.md).</sub>

---

## 💸 Why Codex Transcribe?

Transcription APIs bill by the minute. Codex Transcribe routes audio through the transcription feature already included with a ChatGPT account, so **you get a Whisper-compatible API without paying for API usage**.

- **✅ Works with free ChatGPT accounts.** No Plus, Pro, or OpenAI API billing required. Sign in with any ChatGPT account.
- **🔌 Drop-in replacement.** Point any OpenAI SDK or Whisper client at `http://<your-server>/v1` and keep your existing code.
- **🔁 Multi-account failover.** Connect several accounts; if one fails, requests move to the next automatically.

| | OpenAI Whisper API | **Codex Transcribe** |
| --- | --- | --- |
| Price | Billed per audio minute | **$0, uses your ChatGPT account** |
| Account needed | OpenAI API account with billing | **Any ChatGPT account, including free** |
| API shape | `POST /v1/audio/transcriptions` | **Same endpoint, same response** |
| Hosting | OpenAI cloud | Self-hosted (laptop, homelab, or VPS) |

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8378/v1", api_key="sk-dictate-YOUR_KEY")
with open("recording.wav", "rb") as f:
    print(client.audio.transcriptions.create(model="whisper-1", file=f).text)
```

---

## ✨ Key Features

- **💰 Free transcription API:** Uses your ChatGPT account session instead of paid API credits. Free accounts are supported.
- **⚡ Drop-in OpenAI Whisper API:** Fully compatible with `POST /v1/audio/transcriptions`. Any client built for OpenAI Whisper works out of the box.
- **🖥️ Web Dashboard:** Connect ChatGPT accounts, check health and latency, issue API keys, and copy ready-made cURL / Python / Node snippets.
- **🎙️ Built-in Playground:** Use **Dictate** to stream audio and append the result to an editable draft. **Dictation settings** control when live text appears and let you review a recording before sending it. If streaming is interrupted, the dashboard transcribes the recorded clip when you stop.
- **🔁 Multi-account Failover:** Standby accounts take over automatically when the active one fails.
- **🐧 System-wide Voice Typing:** Pre-configured [Voxtype integration](docs/voxtype.md) for global Linux push-to-talk speech-to-text.
- **🔒 Privacy & Security:** Local loopback by default, credentials in your OS's native secure store, password-protected dashboard, and no server-side audio retention.
- **🐳 One-Command Deployment:** Run anywhere with Docker Compose or a standalone Go binary.

---

## 🖥️ Web Management Dashboard

Open `http://127.0.0.1:8378/accounts` to connect ChatGPT accounts (free or paid), create API keys, grab copy-paste code snippets, and test with your microphone:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/dashboard-ui-dark.png">
  <img alt="Codex Transcribe web dashboard" src="docs/assets/dashboard-ui.png">
</picture>

---

## 🖥️ Platform Support

| | Windows | macOS | Linux |
| --- | --- | --- | --- |
| Architectures | x64, ARM64 | Intel, Apple Silicon | x64, ARM64 |
| Credentials stored in | Your Windows profile, encrypted with DPAPI | macOS Keychain | Desktop keyring (Secret Service) |
| Release download | `.zip` | `.tar.gz` | `.tar.gz` |

Windows builds are available from v0.2.0. Docker works everywhere Docker does. Headless servers without a keyring can set `CODEX_DICTATE_CREDENTIAL_STORE=file`.

---

## 🚀 Quick Start

### Option 1: Background service (recommended)

Download the release for your OS, verify its checksum, and install it as a background service. It starts right away and again every time you log in, with no terminal window to keep open. No administrator rights are needed.

**Windows (PowerShell):**

```powershell
$version = "v0.3.0"
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$zip = "codex-transcribe_${version}_windows_${arch}.zip"
$base = "https://github.com/DaDecky/codex-transcribe/releases/download/$version"

Invoke-WebRequest "$base/$zip" -OutFile $zip
Invoke-WebRequest "$base/$zip.sha256" -OutFile "$zip.sha256"
if ((Get-FileHash $zip -Algorithm SHA256).Hash -ne (Get-Content "$zip.sha256").Split(" ")[0]) { throw "Checksum mismatch" }

Expand-Archive $zip -DestinationPath codex-transcribe
.\codex-transcribe\codex-transcribe.exe service install
```

**macOS / Linux:**

```sh
version=v0.3.0
platform=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
archive="codex-transcribe_${version}_${platform}_${arch}.tar.gz"
base="https://github.com/DaDecky/codex-transcribe/releases/download/${version}"

curl -fLO "${base}/${archive}"
curl -fLO "${base}/${archive}.sha256"
(sha256sum -c "${archive}.sha256" 2>/dev/null || shasum -a 256 -c "${archive}.sha256") \
  && tar -xzf "${archive}" && ./codex-transcribe service install
```

Then open **`http://127.0.0.1:8378/accounts`**, set your dashboard password, connect your ChatGPT account (a free one is fine), and create an API key. That's it: you now have a free Whisper-compatible endpoint.

| | Windows | macOS | Linux |
| --- | --- | --- | --- |
| Runs from | `%LocalAppData%\Programs\codex-transcribe` | `~/Library/Application Support/codex-transcribe/bin` | `~/.local/share/codex-transcribe/bin` |
| Starts at login via | `HKCU\…\Run` entry | LaunchAgent | systemd user unit |
| Logs | `%LocalAppData%\codex-transcribe\logs` | `~/Library/Logs/codex-transcribe.log` | `journalctl --user -u codex-transcribe` |

Manage it with `codex-transcribe service status | stop | start | uninstall`. Uninstalling keeps your accounts, API keys and dashboard password. To upgrade, download the new release and run `service install` again.

The binaries are not code-signed yet: Windows SmartScreen may ask you to confirm, and on macOS you may need to allow the app in **System Settings → Privacy & Security**.

### Option 2: Docker Compose

Best for servers and homelabs:

```sh
git clone https://github.com/DaDecky/codex-transcribe.git
cd codex-transcribe
docker compose up -d --build
```

Then open **`http://127.0.0.1:8378/accounts`** as above. See the [Docker guide](docs/docker.md) for remote hosts.

### Option 3: Run in a terminal or build from source

To try it without installing anything, run the downloaded binary directly (`codex-transcribe.exe` or `./codex-transcribe`); it stops when you close the terminal. To build it yourself (Go 1.27.1+):

```sh
git clone https://github.com/DaDecky/codex-transcribe.git
cd codex-transcribe
go build -o codex-transcribe .
./codex-transcribe
```

---

## 💻 API Usage & Terminal Example

![Codex Transcribe Terminal Demo](docs/assets/terminal-preview.png)

Send any audio file to the proxy just like you would with the official OpenAI API:

```sh
curl http://127.0.0.1:8378/v1/audio/transcriptions \
  -H "Authorization: Bearer sk-dictate-YOUR_KEY" \
  -F "file=@recording.wav;type=audio/wav" \
  -F "model=whisper-1"
```

**Response (`application/json`):**
```json
{
  "text": "And so, my fellow Americans, ask not what your country can do for you; ask what you can do for your country."
}
```

*Pass `-F "response_format=text"` for plain text output.* `GET /v1/models` returns available OpenAI model IDs for client setup and connection checks.

### OpenAI-compatible dictation apps

If your app sends extra transcription fields or requires a GPT-4o model ID, enable compatibility mode. Strict validation is the default. Both modes use the same API key for model discovery and transcription.

- **Windows (PowerShell)** — run `.\codex-transcribe\codex-transcribe.exe service install -compat-mode` from the download directory.
- **Linux or macOS** — run `./codex-transcribe service install -compat-mode`.
- **Docker Compose** — add `CODEX_TRANSCRIBE_COMPAT_MODE: "true"` under the existing `environment` section of the `codex-transcribe` service, then run `docker compose up -d`.

A service upgrade keeps the saved setting. Use `service install -compat-mode=false` to return to strict mode. Installed services use their saved setting even when the environment variable is set.

The IDs `whisper-1`, `gpt-4o-transcribe` and `gpt-4o-mini-transcribe` all use the same backend. ChatGPT selects the recognition model. The server ignores `prompt`, `temperature`, `timestamp_granularities` and `timestamp_granularities[]` in compatibility mode and lists ignored fields in the `X-Codex-Transcribe-Ignored-Params` response header.

Use `verbose_json` only if your app needs the transcript text. The server always returns `duration: 0` as a placeholder. The `language` field echoes your hint or returns an empty string for automatic detection or an omitted hint. The response contains no detected language, segments or word timestamps.

---

## 🎙️ Desktop Voice Typing with Voxtype

Turn `codex-transcribe` into a system-wide push-to-talk voice typing tool on Linux:

```sh
# Automated installer for Linux (systemd user service)
python3 scripts/install-voxtype.py install
```

Hold your hotkey (e.g. `Super + D`), speak, and your words are typed directly into the active window. See [docs/voxtype.md](docs/voxtype.md) for custom bindings, audio devices, and service controls.

For Oh My Pi users, native recording is managed automatically via [omp-dictation](https://github.com/DaDecky/omp-dictation).

---

## ⚙️ Configuration & Flags

| Flag / Environment Variable | Default | Description |
| --- | --- | --- |
| `-listen` | `127.0.0.1:8378` | Host and port to bind |
| `CODEX_DICTATE_CREDENTIAL_STORE` | `keyring` | Credential backend: `keyring` (the OS-native store, see [Platform support](#-platform-support)) or `file` (headless/Docker) |
| `CODEX_DICTATE_PUBLIC_URL` | *(none)* | Public HTTPS origin when running behind reverse proxy |
| `CODEX_TRANSCRIBE_API_KEY` | *(none)* | Optional static consumer Bearer key |
| `-auth-file` | `~/.codex/auth.json` | Explicit path for legacy Codex auth file |
| `-timeout` | `90s` | Upstream transcription timeout |
| `-max-upload-mib` | `25` | Maximum multipart request size (1–1024 MiB) |
| `-compat-mode` / `CODEX_TRANSCRIBE_COMPAT_MODE` | `false` | Optional OpenAI client compatibility mode: ignores `prompt`, `temperature`, and `timestamp_granularities[]` (reported via `X-Codex-Transcribe-Ignored-Params`), aliases `gpt-4o-transcribe` / `gpt-4o-mini-transcribe`, and accepts `verbose_json` |

---

## 📚 Documentation

- [Production VPS & Caddy Deployment](docs/production.md) — Automatic HTTPS, custom domain, and hardened reverse proxy.
- [Docker Setup Guide](docs/docker.md) — Volumes, environment configuration, and persistence.
- [Voxtype Integration Guide](docs/voxtype.md) — Push-to-talk setup, sound devices, and desktop insertion.
- [How the demo was made](docs/demo.md) — Recording setup, what is real, and what was edited.

---

## ⚠️ Disclaimer

This is an unofficial integration calling ChatGPT's internal `/backend-api/transcribe` endpoint via Codex authentication. It is not affiliated with or endorsed by OpenAI. Use your own account in compliance with OpenAI terms. "Free" means no API billing from this project; usage limits and availability depend on what ChatGPT allows for your account and may change at any time.

---

## 📄 License

MIT © [DaDecky](https://github.com/DaDecky). Acknowledgments to [sicko7947](https://github.com/sicko7947) for inspiration and initial browser headers.

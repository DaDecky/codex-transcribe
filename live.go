package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const liveFrameLimit = 4096

type liveUpdate struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type streamEvent struct {
	Type      string `json:"type"`
	Utterance string `json:"utterance_id"`
	Revision  int    `json:"revision"`
	Text      string `json:"text"`
	Fatal     bool   `json:"fatal"`
	Session   struct {
		Status string `json:"status"`
	} `json:"session"`
}

type liveUtterance struct {
	text     string
	revision int
	final    bool
}

func (p *proxy) liveTranscription(w http.ResponseWriter, r *http.Request) {
	// The upgrade uses the dashboard cookie. Match the full origin, including
	// its port, so another service on localhost cannot open a stream.
	expected, err := publicOrigin()
	if err != nil {
		http.Error(w, "Invalid dashboard origin", http.StatusForbidden)
		return
	}
	if expected == "" {
		expected = "http://" + r.Host
	}
	if r.Header.Get("Origin") != expected {
		http.Error(w, "Invalid dashboard origin", http.StatusForbidden)
		return
	}
	rate, err := strconv.Atoi(r.URL.Query().Get("rate"))
	if err != nil || rate < 8000 || rate > 96000 {
		http.Error(w, "Invalid audio sample rate", http.StatusBadRequest)
		return
	}
	browser, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer browser.CloseNow()
	browser.SetReadLimit(liveFrameLimit)

	ctx, cancel := context.WithTimeout(context.Background(), 85*time.Second)
	defer cancel()
	// The browser recovers from any close that was not preceded by "done".
	_ = p.relayLive(ctx, browser, rate)
}

func (p *proxy) openLive(ctx context.Context, rate int) (*websocket.Conn, error) {
	var token string
	if p.standalone {
		var err error
		token, _, err = loadAuth()
		if err != nil {
			return nil, err
		}
	} else {
		auth, err := loadCredentials(p.authFile)
		if err != nil {
			return nil, err
		}
		token = auth.Tokens.AccessToken
	}
	startCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	headers := http.Header{"Origin": {"https://chatgpt.com"}, "User-Agent": {browserUserAgent}}
	if p.userAgent != "" {
		headers.Set("User-Agent", p.userAgent)
	}
	conn, _, err := websocket.Dial(startCtx, p.streamURL, &websocket.DialOptions{
		HTTPClient:   p.client,
		HTTPHeader:   headers,
		Subprotocols: []string{"chatgpt-dictation", "openai-bearer." + token},
	})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(maxUpstreamResponse)

	config := map[string]any{
		"input_audio_format": "pcm16", "sample_rate_hz": rate, "num_channels": 1,
		"provider_mode": "streaming_sse", "transcript_delivery_mode": "segment",
		"max_buffer_size_bytes": 4 << 20, "max_utterance_duration_ms": 30000, "session_ttl_ms": 300000,
		"vad": map[string]any{"type": "server_vad", "threshold": 0.5, "prefix_padding_ms": 300, "silence_duration_ms": 500},
	}
	if err := wsjson.Write(startCtx, conn, map[string]any{"type": "session.start", "config": config}); err != nil {
		conn.CloseNow()
		return nil, err
	}
	var event streamEvent
	if err := wsjson.Read(startCtx, conn, &event); err != nil || event.Type != "session.started" {
		conn.CloseNow()
		return nil, errors.New("ChatGPT did not start the dictation session")
	}
	return conn, nil
}

func (p *proxy) relayLive(ctx context.Context, browser *websocket.Conn, rate int) error {
	upstream, err := p.openLive(ctx, rate)
	if err != nil {
		return err
	}
	defer upstream.CloseNow()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := wsjson.Write(ctx, browser, liveUpdate{Type: "ready"}); err != nil {
		return err
	}
	var stopping atomic.Bool
	go func() {
		defer cancel()
		forwardLiveAudio(ctx, browser, upstream, rate, &stopping)
	}()

	byID := make(map[string]*liveUtterance)
	var ordered []*liveUtterance
	for {
		var event streamEvent
		err := wsjson.Read(ctx, upstream, &event)
		closed := err == nil && event.Type == "session.updated" && event.Session.Status == "closed"
		if closed || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			if !stopping.Load() {
				return errors.New("dictation closed during capture")
			}
			for _, part := range ordered {
				if part.text != "" && !part.final {
					return errors.New("dictation closed with unfinished speech")
				}
			}
			return wsjson.Write(ctx, browser, liveUpdate{Type: "done", Text: joinLiveText(ordered)})
		}
		if err != nil {
			return err
		}
		switch event.Type {
		case "transcript.failed", "error":
			return errors.New("ChatGPT could not transcribe the live audio")
		case "session.error":
			if event.Fatal {
				return errors.New("ChatGPT ended the dictation session")
			}
		case "speech.started", "transcript.segment", "transcript.final":
			part := byID[event.Utterance]
			if part == nil {
				part = &liveUtterance{}
				byID[event.Utterance] = part
				ordered = append(ordered, part)
			}
			if event.Type == "speech.started" || part.final || (event.Type != "transcript.final" && event.Revision < part.revision) {
				continue
			}
			part.text = strings.TrimSpace(event.Text)
			part.revision = event.Revision
			part.final = event.Type == "transcript.final"
			if err := wsjson.Write(ctx, browser, liveUpdate{Type: "update", Text: joinLiveText(ordered)}); err != nil {
				return err
			}
		}
	}
}

func joinLiveText(parts []*liveUtterance) string {
	var text []string
	for _, part := range parts {
		if part.text != "" {
			text = append(text, part.text)
		}
	}
	return strings.Join(text, " ")
}

func forwardLiveAudio(ctx context.Context, browser, upstream *websocket.Conn, rate int, stopping *atomic.Bool) {
	remaining := rate * 2 * 60
	for {
		kind, frame, err := browser.Read(ctx)
		if err != nil || stopping.Load() {
			return
		}
		if kind == websocket.MessageText && string(frame) == "stop" {
			stopping.Store(true)
			// Give the server VAD trailing silence to flush the last utterance.
			if writeLivePCM(ctx, upstream, make([]byte, rate/4*2)) != nil ||
				wsjson.Write(ctx, upstream, map[string]string{"type": "session.close"}) != nil {
				return
			}
			continue
		}
		if kind != websocket.MessageBinary || len(frame) == 0 || len(frame)%2 != 0 || len(frame) > remaining {
			return
		}
		remaining -= len(frame)
		if writeLivePCM(ctx, upstream, frame) != nil {
			return
		}
	}
}

func writeLivePCM(ctx context.Context, upstream *websocket.Conn, pcm []byte) error {
	return wsjson.Write(ctx, upstream, map[string]string{
		"type": "audio.append", "audio": base64.StdEncoding.EncodeToString(pcm),
	})
}

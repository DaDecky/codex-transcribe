package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestLiveTranscriptionRevisionsAndFinalization(t *testing.T) {
	isolateConfig(t)
	password := "test-live-password"
	setup := authRequest("setup", password, password, nil)
	if setup.Code != http.StatusOK {
		t.Fatal("could not set up dashboard")
	}
	cookie := setup.Result().Cookies()[0]
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	audio := bytes.Repeat([]byte{1, 0}, 2048)

	for _, finalized := range []bool{true, false} {
		name := "complete"
		if !finalized {
			name = "unfinished"
		}
		t.Run(name, func(t *testing.T) {
			p := testProxy(t, func(w http.ResponseWriter, r *http.Request) {
				upstream, err := websocket.Accept(w, r, &websocket.AcceptOptions{
					OriginPatterns: []string{"https://chatgpt.com"},
					Subprotocols:   []string{"chatgpt-dictation"},
				})
				if err != nil {
					t.Error(err)
					return
				}
				defer upstream.CloseNow()
				var msg struct {
					Type   string `json:"type"`
					Audio  string `json:"audio"`
					Config struct {
						Delivery string `json:"transcript_delivery_mode"`
					} `json:"config"`
				}
				if err := wsjson.Read(ctx, upstream, &msg); err != nil || msg.Type != "session.start" || msg.Config.Delivery != "segment" {
					t.Errorf("expected session.start with segment delivery, got %v, %v", msg, err)
					return
				}
				if err := wsjson.Write(ctx, upstream, streamEvent{Type: "session.started"}); err != nil {
					t.Error(err)
					return
				}
				if err := wsjson.Read(ctx, upstream, &msg); err != nil || msg.Type != "audio.append" || msg.Audio != base64.StdEncoding.EncodeToString(audio) {
					t.Errorf("audio frame was not forwarded: %v", err)
					return
				}
				for _, event := range []streamEvent{
					{Type: "transcript.segment", Utterance: "first", Revision: 1, Text: "Hello"},
					{Type: "transcript.segment", Utterance: "first", Revision: 2, Text: "Hello world"},
					{Type: "transcript.segment", Utterance: "first", Revision: 1, Text: "Old revision"},
				} {
					if err := wsjson.Write(ctx, upstream, event); err != nil {
						t.Error(err)
						return
					}
				}
				for _, kind := range []string{"audio.append", "session.close"} {
					if err := wsjson.Read(ctx, upstream, &msg); err != nil || msg.Type != kind {
						t.Errorf("expected %s at stop, got %s, %v", kind, msg.Type, err)
						return
					}
				}
				if finalized {
					if err := wsjson.Write(ctx, upstream, streamEvent{Type: "transcript.final", Utterance: "first", Text: "Hello world."}); err != nil {
						t.Error(err)
						return
					}
				}
				if err := wsjson.Write(ctx, upstream, map[string]any{
					"type": "session.updated", "session": map[string]string{"status": "closed"},
				}); err != nil {
					t.Error(err)
				}
			})
			p.streamURL = p.upstreamURL
			app := httptest.NewServer(p.handler())
			defer app.Close()
			browser, _, err := websocket.Dial(ctx, app.URL+"/accounts/transcriptions/live?rate=16000", &websocket.DialOptions{
				HTTPHeader: http.Header{"Origin": {app.URL}, "Cookie": {cookie.Name + "=" + cookie.Value}},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer browser.CloseNow()
			expect := func(kind, text string) {
				t.Helper()
				var update liveUpdate
				if err := wsjson.Read(ctx, browser, &update); err != nil || update != (liveUpdate{Type: kind, Text: text}) {
					t.Fatalf("expected %s %q, got %v, %v", kind, text, update, err)
				}
			}
			expect("ready", "")
			if err := browser.Write(ctx, websocket.MessageBinary, audio); err != nil {
				t.Fatal(err)
			}
			expect("update", "Hello")
			expect("update", "Hello world")
			if err := browser.Write(ctx, websocket.MessageText, []byte("stop")); err != nil {
				t.Fatal(err)
			}
			if finalized {
				expect("update", "Hello world.")
				expect("done", "Hello world.")
			} else {
				var update liveUpdate
				if err := wsjson.Read(ctx, browser, &update); err == nil || ctx.Err() != nil {
					t.Fatalf("unfinished stream should close promptly without a final result, got %v, %v", update, err)
				}
			}
		})
	}
}

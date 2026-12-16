package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testProxy(t *testing.T, upstream http.HandlerFunc) *proxy {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "auth.json")
	writeTestAuth(t, path, "test-token")
	return &proxy{authFile: path, maxUpload: 25 << 20, upstreamURL: server.URL, client: server.Client()}
}

func writeTestAuth(t *testing.T, path, token string) {
	t.Helper()
	data := fmt.Sprintf(`{"tokens":{"access_token":%q,"account_id":"test-account"}}`, token)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

type field struct{ name, value string }

func uploadRequest(t *testing.T, fields []field, files ...[]byte) *http.Request {
	t.Helper()
	var data bytes.Buffer
	body := multipart.NewWriter(&data)
	for _, f := range fields {
		if err := body.WriteField(f.name, f.value); err != nil {
			t.Fatal(err)
		}
	}
	for _, audio := range files {
		part, err := body.CreateFormFile("file", "recording.wav")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(audio); err != nil {
			t.Fatal(err)
		}
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", bytes.NewReader(data.Bytes()))
	req.Header.Set("Content-Type", body.FormDataContentType())
	return req
}

func serve(p *proxy, req *http.Request) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	p.handler().ServeHTTP(response, req)
	return response
}

func assertError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", response.Code, status, response.Body.String())
	}
	var result struct {
		Error apiError `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("invalid error JSON: %v", err)
	}
	if result.Error.Code != code {
		t.Fatalf("error code = %q, want %q", result.Error.Code, code)
	}
}

func successfulUpstream(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"text":"Hello, dunia.","asset_pointer":"private-asset"}`)
}

func TestResponseFormats(t *testing.T) {
	p := testProxy(t, successfulUpstream)
	for _, test := range []struct{ format, contentType, body string }{
		{"json", "application/json", "{\"text\":\"Hello, dunia.\"}\n"},
		{"text", "text/plain; charset=utf-8", "Hello, dunia."},
	} {
		t.Run(test.format, func(t *testing.T) {
			response := serve(p, uploadRequest(t, []field{{"response_format", test.format}}, []byte("audio")))
			if response.Code != http.StatusOK || response.Body.String() != test.body || response.Header().Get("Content-Type") != test.contentType {
				t.Fatalf("unexpected response: %d %s %q", response.Code, response.Header().Get("Content-Type"), response.Body.String())
			}
		})
	}
}

func TestRejectedUploads(t *testing.T) {
	p := testProxy(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("invalid request reached upstream") })
	for _, test := range []struct {
		name   string
		fields []field
		files  [][]byte
		code   string
	}{
		{"missing", nil, nil, "missing_file"},
		{"empty", nil, [][]byte{{}}, "missing_file"},
		{"duplicate_file", nil, [][]byte{[]byte("a"), []byte("b")}, "duplicate_parameter"},
		{"unsupported_field", []field{{"prompt", "do not silently ignore me"}}, [][]byte{[]byte("a")}, "unsupported_parameter"},
		{"duplicate_language", []field{{"language", "en"}, {"language", "id"}}, [][]byte{[]byte("a")}, "duplicate_parameter"},
		{"unsupported_model", []field{{"model", "gpt-4o-transcribe"}}, [][]byte{[]byte("a")}, "unsupported_model"},
		{"unsupported_format", []field{{"response_format", "srt"}}, [][]byte{[]byte("a")}, "unsupported_response_format"},
		{"invalid_language", []field{{"language", "en\r\nsecret"}}, [][]byte{[]byte("a")}, "invalid_language"},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertError(t, serve(p, uploadRequest(t, test.fields, test.files...)), 400, test.code)
		})
	}
}

func TestMalformedMultipart(t *testing.T) {
	p := testProxy(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("invalid multipart reached upstream") })
	for _, contentType := range []string{"application/json", "multipart/form-data", "multipart/form-data; boundary=broken"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader("truncated"))
		req.Header.Set("Content-Type", contentType)
		assertError(t, serve(p, req), 400, "invalid_multipart")
	}
}

func TestUploadLimitBoundary(t *testing.T) {
	p := testProxy(t, successfulUpstream)
	request := uploadRequest(t, nil, []byte("audio"))
	p.maxUpload = request.ContentLength
	if response := serve(p, request); response.Code != 200 {
		t.Fatalf("exact limit rejected: %s", response.Body.String())
	}
	request = uploadRequest(t, nil, []byte("audio"))
	p.maxUpload = request.ContentLength - 1
	assertError(t, serve(p, request), 413, "upload_too_large")
}

func TestTemporaryUploadsAreRemoved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	p := testProxy(t, successfulUpstream)
	response := serve(p, uploadRequest(t, nil, bytes.Repeat([]byte("a"), (1<<20)+1)))
	if response.Code != 200 {
		t.Fatalf("disk-spooled upload failed: %s", response.Body.String())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "multipart-") {
			t.Fatalf("audio persisted after response: %s", entry.Name())
		}
	}
}

func TestProxyAuthentication(t *testing.T) {
	p := testProxy(t, successfulUpstream)
	p.apiKey = "local-secret"
	for _, auth := range []string{"", "Bearer wrong", "Basic local-secret"} {
		req := uploadRequest(t, nil, []byte("audio"))
		req.Header.Set("Authorization", auth)
		assertError(t, serve(p, req), 401, "invalid_api_key")
	}
	req := uploadRequest(t, nil, []byte("audio"))
	req.Header.Set("Authorization", "Bearer local-secret")
	if response := serve(p, req); response.Code != 200 {
		t.Fatalf("authorized transcription rejected: %s", response.Body.String())
	}
}

func TestCredentialsReloadAfterRotation(t *testing.T) {
	p := testProxy(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Header.Get("Authorization") != "Bearer refreshed-token" {
			w.WriteHeader(401)
			return
		}
		_, _ = io.WriteString(w, `{"text":"Recovered after rotation."}`)
	})
	assertError(t, serve(p, uploadRequest(t, nil, []byte("audio"))), 502, "codex_auth_rejected")
	writeTestAuth(t, p.authFile, "refreshed-token")
	response := serve(p, uploadRequest(t, nil, []byte("audio")))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "Recovered after rotation.") {
		t.Fatalf("proxy retained stale credentials: %s", response.Body.String())
	}
}

func TestUnavailableCredentials(t *testing.T) {
	p := testProxy(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("missing credentials reached upstream") })
	for _, data := range []string{`{`, `{}`, `{"tokens":{"access_token":" "}}`} {
		if err := os.WriteFile(p.authFile, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		assertError(t, serve(p, uploadRequest(t, nil, []byte("audio"))), 503, "codex_auth_unavailable")
	}
}

func TestUpstreamFailuresAreSanitized(t *testing.T) {
	for _, test := range []struct {
		upstream, status int
		code             string
	}{
		{401, 502, "codex_auth_rejected"},
		{403, 502, "upstream_forbidden"},
		{429, 429, "upstream_rate_limited"},
		{415, 400, "upstream_audio_rejected"},
		{503, 502, "upstream_error"},
	} {
		t.Run(test.code, func(t *testing.T) {
			p := testProxy(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Retry-After", "17")
				w.WriteHeader(test.upstream)
				_, _ = io.WriteString(w, "upstream-private-detail test-token")
			})
			response := serve(p, uploadRequest(t, nil, []byte("audio")))
			assertError(t, response, test.status, test.code)
			if strings.Contains(response.Body.String(), "upstream-private-detail") || strings.Contains(response.Body.String(), "test-token") {
				t.Fatal("upstream details leaked to client")
			}
			if test.upstream == 429 && response.Header().Get("Retry-After") != "17" {
				t.Fatal("rate limit retry information was lost")
			}
		})
	}
}

func TestUpstreamTranscriptValidation(t *testing.T) {
	for _, body := range []string{`{"text":null}`, `{}`, `<html>challenge</html>`, `{"text":42}`, strings.Repeat("x", maxUpstreamResponse+1)} {
		p := testProxy(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, body)
		})
		assertError(t, serve(p, uploadRequest(t, nil, []byte("audio"))), 502, "invalid_upstream_response")
	}
	p := testProxy(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"text":""}`)
	})
	response := serve(p, uploadRequest(t, nil, []byte("silence")))
	if response.Code != 200 || response.Body.String() != "{\"text\":\"\"}\n" {
		t.Fatalf("valid silence transcript rejected: %s", response.Body.String())
	}
}

func TestClientCancellationReachesUpstream(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	p := testProxy(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(canceled)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := uploadRequest(t, nil, []byte("audio")).WithContext(ctx)
	done := make(chan struct{})
	go func() { defer close(done); serve(p, req) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream never received the request")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream kept processing canceled audio")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("request writer did not terminate after cancellation")
	}
}

func TestNonLoopbackListenerRequiresAuthentication(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8378", "[::]:8378", "localhost:8378", "192.168.1.20:8378"} {
		if err := validateListen(addr, ""); err == nil {
			t.Fatalf("unauthenticated non-literal-loopback address accepted: %s", addr)
		}
	}
	if err := validateListen("127.0.0.1:8378", ""); err != nil {
		t.Fatal(err)
	}
	if err := validateListen("[::1]:8378", ""); err != nil {
		t.Fatal(err)
	}
	if err := validateListen("0.0.0.0:8378", "configured-secret"); err != nil {
		t.Fatal(err)
	}
}

func TestUpstreamTransportDisablesKeepAlivesAndSetsHTTP2HealthChecks(t *testing.T) {
	tr := newUpstreamTransport()
	if !tr.DisableKeepAlives {
		t.Fatal("expected DisableKeepAlives to prevent stale pooled connections across network changes")
	}
	if tr.HTTP2 == nil || tr.HTTP2.SendPingTimeout <= 0 || tr.HTTP2.PingTimeout <= 0 || tr.HTTP2.WriteByteTimeout <= 0 {
		t.Fatalf("expected HTTP/2 liveness timeouts to be configured, got %+v", tr.HTTP2)
	}
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	var addrs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addrs = append(addrs, r.RemoteAddr)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	for i := 0; i < 2; i++ {
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if len(addrs) != 2 || addrs[0] == addrs[1] {
		t.Fatalf("expected fresh TCP connections per request, got %v", addrs)
	}
}

func TestModelsEndpointAndAuthentication(t *testing.T) {
	p := testProxy(t, successfulUpstream)

	resp := serve(p, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("strict GET /v1/models status = %d, want 200; body: %s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Object string        `json:"object"`
		Data   []openAIModel `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Object != "list" || len(payload.Data) != 1 || payload.Data[0].ID != "whisper-1" {
		t.Fatalf("unexpected strict models payload: %+v", payload)
	}

	p.compatMode = true
	compatResp := serve(p, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if compatResp.Code != http.StatusOK {
		t.Fatalf("compat GET /v1/models status = %d, want 200", compatResp.Code)
	}
	if err := json.Unmarshal(compatResp.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 3 || payload.Data[0].ID != "whisper-1" || payload.Data[1].ID != "gpt-4o-transcribe" || payload.Data[2].ID != "gpt-4o-mini-transcribe" {
		t.Fatalf("unexpected compat models payload: %+v", payload)
	}

	wrongMethod := serve(p, httptest.NewRequest(http.MethodPost, "/v1/models", nil))
	assertError(t, wrongMethod, http.StatusMethodNotAllowed, "method_not_allowed")
	if allow := wrongMethod.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q, want %q", allow, "GET, HEAD")
	}

	p.apiKey = "local-secret"
	for _, auth := range []string{"", "Bearer wrong", "Basic local-secret"} {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		assertError(t, serve(p, req), http.StatusUnauthorized, "invalid_api_key")
	}
	authedReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	authedReq.Header.Set("Authorization", "Bearer local-secret")
	if got := serve(p, authedReq); got.Code != http.StatusOK {
		t.Fatalf("authorized GET /v1/models rejected: %d %s", got.Code, got.Body.String())
	}
}

func TestCompatModeUploads(t *testing.T) {
	p := testProxy(t, successfulUpstream)
	p.compatMode = true

	req := uploadRequest(t, []field{
		{"model", "gpt-4o-transcribe"},
		{"prompt", "Handy, Codex"},
		{"temperature", "0"},
		{"timestamp_granularities[]", "word"},
		{"timestamp_granularities[]", "segment"},
		{"response_format", "verbose_json"},
		{"language", "en"},
	}, []byte("audio"))
	resp := serve(p, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("compat verbose_json failed: %d %s", resp.Code, resp.Body.String())
	}
	if got := resp.Header().Get("X-Codex-Transcribe-Ignored-Params"); got != "prompt, temperature, timestamp_granularities[]" {
		t.Fatalf("ignored header = %q, want %q", got, "prompt, temperature, timestamp_granularities[]")
	}
	var verbose struct {
		Task     string   `json:"task"`
		Language *string  `json:"language"`
		Duration *float64 `json:"duration"`
		Text     string   `json:"text"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &verbose); err != nil {
		t.Fatal(err)
	}
	if verbose.Task != "transcribe" || verbose.Language == nil || *verbose.Language != "en" || verbose.Duration == nil || *verbose.Duration != 0 || verbose.Text != "Hello, dunia." {
		t.Fatalf("unexpected verbose_json body: %s", resp.Body.String())
	}

	autoLangReq := uploadRequest(t, []field{{"response_format", "verbose_json"}, {"language", "auto"}}, []byte("audio"))
	autoLangResp := serve(p, autoLangReq)
	if autoLangResp.Code != http.StatusOK {
		t.Fatalf("verbose_json auto language failed: %d %s", autoLangResp.Code, autoLangResp.Body.String())
	}
	if err := json.Unmarshal(autoLangResp.Body.Bytes(), &verbose); err != nil {
		t.Fatal(err)
	}
	if verbose.Language == nil || *verbose.Language != "" {
		t.Fatalf("auto language verbose_json = %s, want empty language string", autoLangResp.Body.String())
	}

	miniReq := uploadRequest(t, []field{{"model", "gpt-4o-mini-transcribe"}}, []byte("audio"))
	miniResp := serve(p, miniReq)
	if miniResp.Code != http.StatusOK {
		t.Fatalf("gpt-4o-mini-transcribe rejected in compat mode: %d %s", miniResp.Code, miniResp.Body.String())
	}
	if got := miniResp.Header().Get("X-Codex-Transcribe-Ignored-Params"); got != "" {
		t.Fatalf("unexpected ignored header when none passed: %q", got)
	}

	for _, test := range []struct {
		name   string
		fields []field
		code   string
	}{
		{"unknown_param", []field{{"unknown_field", "1"}}, "unsupported_parameter"},
		{"duplicate_prompt", []field{{"prompt", "a"}, {"prompt", "b"}}, "duplicate_parameter"},
		{"unknown_model", []field{{"model", "gpt-5-transcribe"}}, "unsupported_model"},
		{"unsupported_format_srt", []field{{"response_format", "srt"}}, "unsupported_response_format"},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertError(t, serve(p, uploadRequest(t, test.fields, []byte("audio"))), http.StatusBadRequest, test.code)
		})
	}
}

func TestResolveCompatMode(t *testing.T) {
	t.Setenv("CODEX_TRANSCRIBE_COMPAT_MODE", "")
	got, err := resolveCompatMode(false, false)
	if err != nil || got {
		t.Fatalf("unset: got (%v, %v), want (false, nil)", got, err)
	}

	t.Setenv("CODEX_TRANSCRIBE_COMPAT_MODE", "true")
	got, err = resolveCompatMode(false, false)
	if err != nil || !got {
		t.Fatalf("env true: got (%v, %v), want (true, nil)", got, err)
	}

	got, err = resolveCompatMode(false, true)
	if err != nil || got {
		t.Fatalf("explicit false override: got (%v, %v), want (false, nil)", got, err)
	}

	t.Setenv("CODEX_TRANSCRIBE_COMPAT_MODE", "0")
	got, err = resolveCompatMode(true, true)
	if err != nil || !got {
		t.Fatalf("explicit true override: got (%v, %v), want (true, nil)", got, err)
	}

	t.Setenv("CODEX_TRANSCRIBE_COMPAT_MODE", "invalid")
	if _, err := resolveCompatMode(false, false); err == nil {
		t.Fatal("expected error for invalid CODEX_TRANSCRIBE_COMPAT_MODE")
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"time"
)

// Browser-style identity used for requests to the private ChatGPT endpoint.
const browserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"

const maxUpstreamResponse = 1 << 20

// newUpstreamTransport avoids reusing stale TCP/HTTP2 sockets across laptop
// sleep or Wi-Fi/IP changes and detects half-open connections quickly instead
// of hanging until the full request timeout.
func newUpstreamTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{
		Timeout: 15 * time.Second,
		KeepAliveConfig: net.KeepAliveConfig{
			Enable:   true,
			Idle:     15 * time.Second,
			Interval: 5 * time.Second,
			Count:    3,
		},
	}).DialContext
	t.TLSHandshakeTimeout = 15 * time.Second
	t.DisableKeepAlives = true
	t.HTTP2 = &http.HTTP2Config{
		SendPingTimeout:  15 * time.Second,
		PingTimeout:      5 * time.Second,
		WriteByteTimeout: 15 * time.Second,
	}
	return t
}

type credentials struct {
	Tokens struct {
		AccessToken string `json:"access_token"`
		AccountID   string `json:"account_id"`
	} `json:"tokens"`
}

type upstreamFailure struct {
	status         int
	code           string
	kind           string
	message        string
	retryAfter     string
	upstreamStatus int
}

func failure(status int, code, kind, message string) *upstreamFailure {
	return &upstreamFailure{status: status, code: code, kind: kind, message: message}
}

func loadCredentials(path string) (credentials, error) {
	var auth credentials
	file, err := os.Open(path)
	if err != nil {
		return auth, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil {
		return auth, err
	}
	if len(data) > 64<<10 {
		return auth, errors.New("auth file exceeds 64 KiB")
	}
	if err := json.Unmarshal(data, &auth); err != nil {
		return auth, err
	}
	if strings.TrimSpace(auth.Tokens.AccessToken) == "" {
		return auth, errors.New("ChatGPT access token is missing")
	}
	return auth, nil
}

func isRetryableUpstream(f *upstreamFailure) bool {
	if f == nil {
		return false
	}
	if f.upstreamStatus == http.StatusUnauthorized ||
		f.upstreamStatus == http.StatusForbidden ||
		f.upstreamStatus == http.StatusTooManyRequests ||
		f.upstreamStatus >= 500 {
		return true
	}
	switch f.code {
	case "codex_auth_rejected", "upstream_forbidden", "upstream_rate_limited",
		"dictate_auth_unavailable", "upstream_unreachable", "upstream_timeout",
		"upstream_request_failed", "upstream_response_failed", "invalid_upstream_response":
		return true
	}
	return false
}

func (p *proxy) recognizeSingle(ctx context.Context, auth credentials, audio io.Reader, header *multipart.FileHeader, language string) (text string, resultFailure *upstreamFailure) {
	reader, writer := io.Pipe()
	body := multipart.NewWriter(writer)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.upstreamURL, reader)
	if err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return "", failure(http.StatusBadGateway, "upstream_request_failed", "server_error", "Cannot create the transcription request.")
	}
	req.Header.Set("Content-Type", body.FormDataContentType())
	setChatGPTHeaders(req.Header, auth, p.userAgent)
	finished := make(chan error, 1)
	go func() {
		err := writeAudioMultipart(body, audio, header, language)
		_ = writer.CloseWithError(err)
		finished <- err
	}()
	resp, requestErr := p.client.Do(req)
	// A response may arrive before the request body is consumed. Closing the
	// pipe unblocks its writer; wait before the caller closes the audio file.
	_ = reader.Close()
	uploadErr := <-finished
	if requestErr != nil {
		var netErr net.Error
		if errors.Is(requestErr, context.DeadlineExceeded) || (errors.As(requestErr, &netErr) && netErr.Timeout()) {
			return "", failure(http.StatusGatewayTimeout, "upstream_timeout", "server_error", "ChatGPT transcription timed out.")
		}
		return "", failure(http.StatusBadGateway, "upstream_unreachable", "server_error", "Cannot reach ChatGPT transcription.")
	}
	defer resp.Body.Close()
	defer func() {
		if resultFailure != nil {
			resultFailure.upstreamStatus = resp.StatusCode
		}
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		f := upstreamStatusFailure(resp)
		if p.standalone && resp.StatusCode == http.StatusUnauthorized {
			f.message = "ChatGPT rejected this account session. Sign in again from the accounts dashboard."
		}
		return "", f
	}
	if uploadErr != nil {
		return "", failure(http.StatusBadGateway, "upstream_upload_failed", "server_error", "Cannot complete the audio upload to ChatGPT.")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamResponse+1))
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return "", failure(http.StatusGatewayTimeout, "upstream_timeout", "server_error", "ChatGPT transcription timed out.")
		}
		return "", failure(http.StatusBadGateway, "upstream_response_failed", "server_error", "Cannot read the ChatGPT response.")
	}
	var result struct {
		Text *string `json:"text"`
	}
	if len(data) > maxUpstreamResponse || json.Unmarshal(data, &result) != nil || result.Text == nil {
		return "", failure(http.StatusBadGateway, "invalid_upstream_response", "server_error", "ChatGPT returned an invalid transcription response.")
	}
	return *result.Text, nil
}

func (p *proxy) recognize(ctx context.Context, openAudio func() (io.ReadCloser, error), header *multipart.FileHeader, language string) (text string, resultFailure *upstreamFailure) {
	if !p.standalone {
		auth, err := loadCredentials(p.authFile)
		if err != nil {
			return "", failure(http.StatusServiceUnavailable, "codex_auth_unavailable", "authentication_error", "Cannot load ChatGPT credentials. Run codex login and check the configured auth file.")
		}
		audio, err := openAudio()
		if err != nil {
			return "", failure(http.StatusInternalServerError, "upload_read_failed", "server_error", "Cannot read the uploaded audio.")
		}
		defer audio.Close()
		return p.recognizeSingle(ctx, auth, audio, header, language)
	}

	candidates, err := readCandidates()
	if err != nil {
		if errors.Is(err, errAllAccountsDisabled) {
			return "", failure(http.StatusServiceUnavailable, "dictate_auth_unavailable", "authentication_error", "All ChatGPT accounts are disabled. Open /accounts to enable one.")
		}
		return "", failure(http.StatusServiceUnavailable, "dictate_auth_unavailable", "authentication_error", "Cannot load or renew Dictate credentials. Open /accounts and check your desktop keyring or sign in again.")
	}

	var lastFailure *upstreamFailure
	for i, acc := range candidates {
		if ctx.Err() != nil {
			return "", failure(http.StatusGatewayTimeout, "upstream_timeout", "server_error", "ChatGPT transcription timed out.")
		}
		s := acc.Session
		if s.ExpiresAt <= time.Now().Add(time.Minute).Unix() {
			if s.RefreshToken == "" {
				_ = markAccountError(acc.ID, "ChatGPT session cannot renew; sign-in needed")
				lastFailure = failure(http.StatusBadGateway, "codex_auth_rejected", "authentication_error", "ChatGPT rejected this account session. Sign in again from the accounts dashboard.")
				continue
			}
			next, err := exchangeTokens(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.RefreshToken}, "client_id": {dictateClientID}}, s)
			if err != nil {
				_ = markAccountError(acc.ID, fmt.Sprintf("Token renewal failed: %v", err))
				lastFailure = failure(http.StatusBadGateway, "codex_auth_rejected", "authentication_error", "ChatGPT rejected this account session. Sign in again from the accounts dashboard.")
				continue
			}
			_ = updateAccountSession(acc.ID, next)
			s = next
		}

		var auth credentials
		auth.Tokens.AccessToken = s.AccessToken
		auth.Tokens.AccountID = s.AccountID

		audio, err := openAudio()
		if err != nil {
			return "", failure(http.StatusInternalServerError, "upload_read_failed", "server_error", "Cannot read the uploaded audio.")
		}

		txt, fail := p.recognizeSingle(ctx, auth, audio, header, language)
		_ = audio.Close()

		if fail == nil {
			if acc.LastError != "" {
				_ = clearAccountError(acc.ID)
			}
			_ = setActiveAccount(acc.ID)
			return txt, nil
		}

		lastFailure = fail
		_ = markAccountError(acc.ID, fail.message)

		if i == len(candidates)-1 || !isRetryableUpstream(fail) {
			break
		}
	}

	if lastFailure != nil {
		return "", lastFailure
	}
	return "", failure(http.StatusServiceUnavailable, "dictate_auth_unavailable", "authentication_error", "No available accounts for transcription.")
}

func writeAudioMultipart(body *multipart.Writer, audio io.Reader, header *multipart.FileHeader, language string) error {
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": header.Filename}))
	contentType := header.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	partHeader.Set("Content-Type", contentType)
	part, err := body.CreatePart(partHeader)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, audio); err != nil {
		return err
	}
	if language != "" && !strings.EqualFold(language, "auto") {
		if err := body.WriteField("language", language); err != nil {
			return err
		}
	}
	return body.Close()
}

func setChatGPTHeaders(header http.Header, auth credentials, userAgent string) {
	if userAgent == "" {
		userAgent = browserUserAgent
	}
	header.Set("Authorization", "Bearer "+auth.Tokens.AccessToken)
	header.Set("User-Agent", userAgent)
	header.Set("Accept", "application/json")
	header.Set("Accept-Language", "en-US,en;q=0.9")
	header.Set("Origin", "https://chatgpt.com")
	header.Set("Referer", "https://chatgpt.com/")
	header.Set("sec-ch-ua", `"Google Chrome";v="149", "Chromium";v="149", "Not_A Brand";v="24"`)
	header.Set("sec-ch-ua-mobile", "?0")
	header.Set("sec-ch-ua-platform", `"macOS"`)
	if auth.Tokens.AccountID != "" {
		header.Set("ChatGPT-Account-ID", auth.Tokens.AccountID)
	}
}

func upstreamStatusFailure(resp *http.Response) *upstreamFailure {
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return failure(http.StatusBadGateway, "codex_auth_rejected", "authentication_error", "ChatGPT rejected the Codex credentials. Refresh the login with Codex and retry.")
	case http.StatusForbidden:
		return failure(http.StatusBadGateway, "upstream_forbidden", "server_error", "ChatGPT denied transcription access. Check the account and browser identity; this private endpoint may have changed.")
	case http.StatusTooManyRequests:
		f := failure(http.StatusTooManyRequests, "upstream_rate_limited", "rate_limit_error", "ChatGPT transcription is rate limited. Retry later.")
		f.retryAfter = resp.Header.Get("Retry-After")
		return f
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return failure(http.StatusBadRequest, "upstream_audio_rejected", "invalid_request_error", "ChatGPT rejected the audio or language hint.")
	default:
		return failure(http.StatusBadGateway, "upstream_error", "server_error", "ChatGPT transcription returned an unexpected HTTP status.")
	}
}

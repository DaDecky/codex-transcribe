package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed accounts.html
var accountsHTML string

//go:embed live-audio.js
var liveAudioJS string

func removeAccount(a accountStore, id string) error {
	found := false
	for i, v := range a.Accounts {
		if v.ID == id {
			a.Accounts = append(a.Accounts[:i], a.Accounts[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return errors.New("account not found")
	}
	if a.Active == id {
		a.Active = firstEnabledAccountID(a.Accounts)
	}
	return saveAccounts(a)
}

func isLoopbackHost(rawHost string) bool {
	host := rawHost
	if h, _, err := net.SplitHostPort(rawHost); err == nil {
		host = h
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Restrict browser access to loopback or the explicitly configured HTTPS origin.
// Mutations require a custom header; cross-origin preflights are rejected.
func dashboardGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		expectedOrigin, err := publicOrigin()
		if err != nil {
			http.Error(w, "Invalid public URL configuration", http.StatusForbidden)
			return
		}
		public := expectedOrigin != ""
		if public {
			if "https://"+r.Host != expectedOrigin {
				http.Error(w, "Invalid dashboard host", http.StatusForbidden)
				return
			}
			origin := r.Header.Get("Origin")
			if (origin != "" && origin != expectedOrigin) || (r.Method != http.MethodGet && origin == "") {
				http.Error(w, "Invalid origin", http.StatusForbidden)
				return
			}
		} else {
			if !isLoopbackHost(r.Host) {
				http.Error(w, "Open dashboard through http://127.0.0.1:<port>/accounts or http://localhost:<port>/accounts", http.StatusForbidden)
				return
			}
			remote, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil || net.ParseIP(remote) == nil || !net.ParseIP(remote).IsLoopback() {
				http.Error(w, "Local access only", http.StatusForbidden)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				originURL, err := url.Parse(origin)
				if err != nil || originURL.Scheme != "http" || !isLoopbackHost(originURL.Host) {
					http.Error(w, "Invalid origin", http.StatusForbidden)
					return
				}
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
			http.Error(w, "Cross-site access blocked", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Dictate-Request") != "1" {
			http.Error(w, "Missing request header", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func registerDashboard(mux *http.ServeMux) {
	mux.HandleFunc("/accounts/auth", dashboardGuard(dashboardAuthAPI))
	mux.HandleFunc("/accounts", dashboardGuard(requireDashboardAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(accountsHTML))
	})))
	mux.HandleFunc("/accounts/api", dashboardGuard(requireDashboardAuth(accountAPI)))
	mux.HandleFunc("GET /accounts/live-audio.js", dashboardGuard(requireDashboardAuth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write([]byte(liveAudioJS))
	})))
}

func accountAPI(w http.ResponseWriter, r *http.Request) {
	p := activeProxy
	if p == nil {
		p = &proxy{standalone: true}
	}
	p.accountAPI(w, r)
}

func (p *proxy) accountAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var input struct {
			Action   string `json:"action"`
			ID       string `json:"id"`
			Label    string `json:"label"`
			Callback string `json:"callback"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&input) != nil {
			writeJSON(w, 400, map[string]string{"error": "Invalid request"})
			return
		}
		if input.Action == "test-all" {
			unlock, err := sessionLock()
			if err != nil {
				writeJSON(w, 503, map[string]string{"error": err.Error()})
				return
			}
			a, err := readAccounts()
			unlock()
			if err != nil {
				writeJSON(w, 503, map[string]string{"error": err.Error()})
				return
			}
			type testResult struct {
				ID        string `json:"id"`
				Label     string `json:"label"`
				Valid     bool   `json:"valid"`
				LatencyMs int64  `json:"latency_ms"`
				Error     string `json:"error,omitempty"`
			}
			results := []testResult{}
			passed, failed, skipped := 0, 0, 0
			for _, acc := range a.Accounts {
				if acc.Disabled {
					skipped++
					continue
				}
				accCopy := acc
				valid, latency, errStr := p.testConnection(r.Context(), &accCopy)
				if valid {
					passed++
				} else {
					failed++
				}
				results = append(results, testResult{
					ID:        acc.ID,
					Label:     acc.Label,
					Valid:     valid,
					LatencyMs: latency,
					Error:     errStr,
				})
			}
			writeJSON(w, 200, map[string]any{
				"ok": true,
				"summary": map[string]int{
					"total":   passed + failed,
					"passed":  passed,
					"failed":  failed,
					"skipped": skipped,
				},
				"results": results,
			})
			return
		}
		if input.Action == "test" {
			if input.ID == "" {
				writeJSON(w, 400, map[string]string{"error": "Account ID required"})
				return
			}
			unlock, err := sessionLock()
			if err != nil {
				writeJSON(w, 503, map[string]string{"error": err.Error()})
				return
			}
			a, err := readAccounts()
			unlock()
			if err != nil {
				writeJSON(w, 503, map[string]string{"error": err.Error()})
				return
			}
			var target *account
			for _, acc := range a.Accounts {
				if acc.ID == input.ID {
					accCopy := acc
					target = &accCopy
					break
				}
			}
			if target == nil {
				writeJSON(w, 404, map[string]string{"error": "Account not found"})
				return
			}
			valid, latency, errStr := p.testConnection(r.Context(), target)
			writeJSON(w, 200, map[string]any{
				"ok":         true,
				"id":         target.ID,
				"label":      target.Label,
				"valid":      valid,
				"latency_ms": latency,
				"error":      errStr,
			})
			return
		}
		if input.Action == "login" {
			link, _, err := beginLogin()
			if err != nil {
				writeJSON(w, 409, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, 200, map[string]string{"url": link})
			return
		}
		if input.Action == "cancel-login" || input.Action == "callback" {
			var err error
			if input.Action == "cancel-login" {
				err = cancelLogin(input.ID)
			} else {
				err = submitCallback(input.Callback)
			}
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, 200, map[string]bool{"ok": true})
			return
		}
		unlock, err := sessionLock()
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": err.Error()})
			return
		}
		defer unlock()
		a, err := readAccounts()
		if err == nil {
			switch input.Action {
			case "activate":
				found := false
				for i := range a.Accounts {
					if a.Accounts[i].ID == input.ID {
						if a.Accounts[i].Disabled {
							err = errors.New("Enable the account before making it active")
							found = true
							break
						}
						a.Active = a.Accounts[i].ID
						a.Accounts[i].LastError = ""
						a.Accounts[i].LastErrorAt = 0
						found = true
						break
					}
				}
				if !found {
					err = errors.New("Account not found")
				} else if err == nil {
					err = saveAccounts(a)
				}
			case "enable":
				found := false
				for i := range a.Accounts {
					if a.Accounts[i].ID == input.ID {
						a.Accounts[i].Disabled = false
						if !hasEnabledActive(a) {
							a.Active = a.Accounts[i].ID
						}
						found = true
						break
					}
				}
				if !found {
					err = errors.New("Account not found")
				} else {
					err = saveAccounts(a)
				}
			case "disable":
				found := false
				for i := range a.Accounts {
					if a.Accounts[i].ID == input.ID {
						a.Accounts[i].Disabled = true
						if a.Active == a.Accounts[i].ID {
							a.Active = firstEnabledAccountID(a.Accounts)
						}
						found = true
						break
					}
				}
				if !found {
					err = errors.New("Account not found")
				} else {
					err = saveAccounts(a)
				}
			case "remove":
				err = removeAccount(a, input.ID)
			case "rename":
				label := strings.TrimSpace(input.Label)
				if label == "" || len(label) > 80 {
					err = errors.New("Use a name between 1 and 80 bytes")
					break
				}
				found := false
				for i := range a.Accounts {
					if a.Accounts[i].ID == input.ID {
						a.Accounts[i].Label = label
						found = true
						break
					}
				}
				if !found {
					err = errors.New("Account not found")
				} else {
					err = saveAccounts(a)
				}
			default:
				err = errors.New("Unknown action")
			}
		}
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	unlock, err := sessionLock()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	defer unlock()
	a, err := readAccounts()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	type publicAccount struct {
		ID           string `json:"id"`
		Label        string `json:"label"`
		Active       bool   `json:"active"`
		Disabled     bool   `json:"disabled"`
		Status       string `json:"status"`
		LastError    string `json:"last_error,omitempty"`
		LastErrorAt  int64  `json:"last_error_at,omitempty"`
		LastTestedAt int64  `json:"last_tested_at,omitempty"`
		LatencyMs    int64  `json:"latency_ms,omitempty"`
	}
	rows := []publicAccount{}
	for _, v := range a.Accounts {
		status := "Ready"
		if v.Disabled {
			status = "Disabled"
		} else if v.LastError != "" {
			status = "Error"
		} else if v.Session.RefreshToken == "" {
			status = "Sign-in needed"
		} else if v.Session.ExpiresAt <= time.Now().Unix() {
			status = "Refresh needed"
		}
		rows = append(rows, publicAccount{
			ID:           v.ID,
			Label:        v.Label,
			Active:       v.ID == a.Active && !v.Disabled,
			Disabled:     v.Disabled,
			Status:       status,
			LastError:    v.LastError,
			LastErrorAt:  v.LastErrorAt,
			LastTestedAt: v.LastTestedAt,
			LatencyMs:    v.LatencyMs,
		})
	}
	pending, message, link, loginID := pendingLogin()
	writeJSON(w, 200, map[string]any{"accounts": rows, "pending": pending, "message": message, "legacy": legacyAuthMode, "login_url": link, "login_id": loginID})
}

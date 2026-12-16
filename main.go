package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func parseBoolEnv(name string) (value bool, set bool, err error) {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return false, false, nil
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, true, nil
	case "1", "true":
		return true, true, nil
	default:
		return false, true, fmt.Errorf("%s must be 1/0 or true/false", name)
	}
}

func resolveCompatMode(flagValue, flagExplicit bool) (bool, error) {
	if flagExplicit {
		return flagValue, nil
	}
	envValue, envSet, err := parseBoolEnv("CODEX_TRANSCRIBE_COMPAT_MODE")
	if err != nil {
		return false, err
	}
	if envSet {
		return envValue, nil
	}
	return false, nil
}

var version = "dev"
var legacyAuthMode bool

func defaultAuthFile() (string, error) {
	if path := os.Getenv("CODEX_TRANSCRIBE_AUTH_FILE"); path != "" {
		return path, nil
	}
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return filepath.Join(home, "auth.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".codex", "auth.json"), nil
}

func validateListen(addr, apiKey string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address: %w", err)
	}
	ip := net.ParseIP(host)
	origin, err := publicOrigin()
	if err != nil {
		return err
	}
	if apiKey == "" && origin == "" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("non-loopback listeners require CODEX_TRANSCRIBE_API_KEY; use a literal loopback IP for unauthenticated local access")
	}
	return nil
}

// openLogFile appends to path, starting over once it exceeds 5 MiB.
func openLogFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > 5<<20 {
		flags |= os.O_TRUNC
	}
	return os.OpenFile(path, flags, 0600)
}

func run() error {
	return runCLI(os.Args[1:], os.Stdout, os.Stderr)
}

func runCLI(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "auth" {
		return authCommand(args)
	}
	if len(args) > 0 && args[0] == "service" {
		return serviceCommand(args[1:], stdout)
	}
	doctor := len(args) > 0 && args[0] == "doctor"
	if doctor {
		args = args[1:]
	}
	flags := flag.NewFlagSet("codex-transcribe", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", "127.0.0.1:8378", "HTTP listen address")
	authMode := flags.String("auth-mode", "keyring", "credential source: keyring (standalone) or codex (legacy auth file)")
	auth := flags.String("auth-file", "", "Codex ChatGPT auth.json path (default: CODEX_TRANSCRIBE_AUTH_FILE, CODEX_HOME/auth.json, or ~/.codex/auth.json; read per request)")
	timeout := flags.Duration("timeout", 90*time.Second, "upstream transcription timeout")
	maxUpload := flags.Int64("max-upload-mib", 25, "maximum entire multipart request size in MiB")
	compatFlag := flags.Bool("compat-mode", false, "accept extra OpenAI client fields (prompt, temperature, gpt-4o-transcribe aliases, verbose_json)")
	showVersion := flags.Bool("version", false, "print version and exit")
	logFile := flags.String("log-file", "", "append logs to this file instead of stderr (used by the Windows background service)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments; run codex-transcribe -help")
	}
	if *showVersion {
		fmt.Fprintf(stdout, "codex-transcribe %s\n", version)
		return nil
	}
	if *logFile != "" {
		f, err := openLogFile(*logFile)
		if err != nil {
			return err
		}
		defer f.Close()
		log.SetOutput(f)
	}
	if store := os.Getenv("CODEX_DICTATE_CREDENTIAL_STORE"); store != "" && store != "keyring" && store != "file" {
		return errors.New("CODEX_DICTATE_CREDENTIAL_STORE must be keyring or file")
	}
	explicitAuth := false
	explicitCompat := false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "auth-file":
			explicitAuth = true
		case "compat-mode":
			explicitCompat = true
		}
	})
	compatMode, err := resolveCompatMode(*compatFlag, explicitCompat)
	if err != nil {
		return err
	}
	if !explicitAuth {
		var err error
		*auth, err = defaultAuthFile()
		if err != nil {
			return fmt.Errorf("resolve Codex auth file: %w", err)
		}
	}
	if *timeout <= 0 || *timeout > time.Hour {
		return errors.New("timeout must be greater than zero and at most 1h")
	}
	if *maxUpload <= 0 || *maxUpload > 1024 {
		return errors.New("max-upload-mib must be between 1 and 1024")
	}
	apiKey := os.Getenv("CODEX_TRANSCRIBE_API_KEY")
	if *authMode != "keyring" && *authMode != "codex" {
		return errors.New("auth-mode must be keyring or codex")
	}
	legacyAuthMode = *authMode == "codex"
	if doctor && !legacyAuthMode {
		return runKeyringDoctor(*listen, apiKey, stdout)
	}
	if doctor {
		return runDoctor(*auth, *listen, apiKey, stdout)
	}
	if err := validateListen(*listen, apiKey); err != nil {
		return err
	}
	unlock, err := sessionLock()
	if err != nil {
		return errors.New("cannot initialize dashboard configuration")
	}
	c, err := readDashboardConfig()
	if err == nil {
		err = initializeDashboardPassword(c)
	}
	unlock()
	if err != nil {
		return fmt.Errorf("cannot initialize dashboard configuration: %w", err)
	}
	client := &http.Client{
		Timeout:   *timeout,
		Transport: newUpstreamTransport(),
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	proxy := &proxy{
		authFile:    *auth,
		standalone:  !legacyAuthMode,
		compatMode:  compatMode,
		managedKeys: true,
		apiKey:      apiKey,
		maxUpload:   *maxUpload << 20,
		upstreamURL: "https://chatgpt.com/backend-api/transcribe",
		streamURL:   "wss://chatgpt.com/backend-api/dictation/stream?client_type=web&dictation_surface=composer",
		userAgent:   os.Getenv("CODEX_TRANSCRIBE_USER_AGENT"),
		client:      client,
	}
	server := &http.Server{
		Addr:              *listen,
		Handler:           proxy.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       *timeout + 10*time.Second,
		WriteTimeout:      *timeout + 15*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
	}()
	log.Printf("listening on http://%s (ChatGPT dictation; audio is uploaded to OpenAI)", listener.Addr())
	err = server.Serve(listener)
	stop()
	<-shutdownDone
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

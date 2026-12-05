package logger

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oronno/privateledger/internal/config"
)

func TestParseLogLevel(t *testing.T) {
	cases := map[string]slog.Level{
		"debug":   slog.LevelDebug,
		"DEBUG":   slog.LevelDebug,
		"info":    slog.LevelInfo,
		"warn":    slog.LevelWarn,
		"warning": slog.LevelWarn,
		"error":   slog.LevelError,
		"":        slog.LevelInfo,
		"verbose": slog.LevelInfo,
	}
	for in, want := range cases {
		if got := parseLogLevel(in); got != want {
			t.Errorf("parseLogLevel(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSetupWritesToRelativeLogFile(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Logging.EnableFileLogging = true
	cfg.Logging.LogFilePath = "server.log"
	cfg.Logging.LogLevel = "warn"

	f, err := Setup(cfg, dir)
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}
	if f == nil {
		t.Fatal("Setup() returned nil file with file logging enabled")
	}
	defer f.Close()

	slog.Info("should-be-filtered")
	slog.Warn("should-be-written")

	data, err := os.ReadFile(filepath.Join(dir, "server.log"))
	if err != nil {
		t.Fatalf("log file not created beside exec dir: %v", err)
	}
	if !strings.Contains(string(data), "should-be-written") {
		t.Errorf("warn message missing from log file: %s", data)
	}
	if strings.Contains(string(data), "should-be-filtered") {
		t.Errorf("info message should be filtered at warn level: %s", data)
	}
}

func TestSetupWithoutFileLogging(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	cfg := config.DefaultConfig()
	cfg.Logging.EnableFileLogging = false
	f, err := Setup(cfg, t.TempDir())
	if err != nil || f != nil {
		t.Fatalf("Setup() = (%v, %v), want (nil, nil)", f, err)
	}
}

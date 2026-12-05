package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadCreatesDefaultConfigWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	want := DefaultConfig()
	if *cfg != *want {
		t.Errorf("Load() = %+v, want defaults %+v", cfg, want)
	}
	if cfg.Server.Port != 8844 || cfg.StartOfMonth != 1 {
		t.Errorf("unexpected defaults: port=%d start_of_month=%d", cfg.Server.Port, cfg.StartOfMonth)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("default config file was not written: %v", err)
	}
}

func TestSaveThenLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	in := DefaultConfig()
	in.Server.Port = 9999
	in.Server.AutoOpenBrowser = false
	in.StartOfMonth = 19
	in.DebugMode = true
	in.Logging.LogLevel = "warn"

	if err := Save(path, in); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if *out != *in {
		t.Errorf("round trip mismatch:\n got  %+v\n want %+v", out, in)
	}
}

func TestLoadValidatesStartOfMonth(t *testing.T) {
	for _, day := range []int{0, -1, 29, 31} {
		path := filepath.Join(t.TempDir(), "config.json")
		cfg := DefaultConfig()
		cfg.StartOfMonth = day
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "start_of_month") {
			t.Errorf("start_of_month=%d: expected validation error, got %v", day, err)
		}
	}
	for _, day := range []int{1, 15, 28} {
		path := filepath.Join(t.TempDir(), "config.json")
		cfg := DefaultConfig()
		cfg.StartOfMonth = day
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err != nil {
			t.Errorf("start_of_month=%d should be valid, got %v", day, err)
		}
	}
}

func TestLoadRejectsInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
}

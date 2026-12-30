package main

import (
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func complete() map[string]string {
	return map[string]string{
		"PORT":                 "8080",
		"METRICS_PORT":         "9090",
		"LOG_LEVEL":            "warn",
		"SHUTDOWN_DELAY_SECS":  "2",
		"REQUEST_TIMEOUT_SECS": "20",
	}
}

func from(variables map[string]string) lookup {
	return func(name string) (string, bool) {
		value, ok := variables[name]
		return value, ok
	}
}

func TestConfigComplete(t *testing.T) {
	want := config{port: 8080, metricsPort: 9090, logLevel: slog.LevelWarn, shutdownDelay: 2 * time.Second, requestTimeout: 20 * time.Second}
	got, err := readConfig(from(complete()))
	if err != nil || got != want {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
}

func TestConfigNamesEveryMissingVariable(t *testing.T) {
	_, err := readConfig(from(map[string]string{}))
	for name := range complete() {
		if err == nil || !strings.Contains(err.Error(), "environment variable "+name+" is not set") {
			t.Errorf("the error does not name %s: %v", name, err)
		}
	}
}

func TestConfigRefusesMalformedValues(t *testing.T) {
	for name, value := range map[string]string{"PORT": "http", "METRICS_PORT": "8080", "LOG_LEVEL": "loud", "REQUEST_TIMEOUT_SECS": "-1"} {
		variables := complete()
		variables[name] = value
		if _, err := readConfig(from(variables)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%s: got %v", name, value, err)
		}
	}
}

func TestConfigFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "level")
	if err := os.WriteFile(path, []byte("error\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	variables := complete()
	delete(variables, "LOG_LEVEL")
	variables["LOG_LEVEL_FILE"] = path
	if got, err := readConfig(from(variables)); err != nil || got.logLevel != slog.LevelError {
		t.Errorf("got %v, %v", got.logLevel, err)
	}

	both := maps.Clone(variables)
	both["LOG_LEVEL"] = "info"
	if _, err := readConfig(from(both)); err == nil {
		t.Error("a variable and its file are both set: no error")
	}
	variables["LOG_LEVEL_FILE"] = path + "-missing"
	if _, err := readConfig(from(variables)); err == nil || !strings.Contains(err.Error(), "LOG_LEVEL_FILE") {
		t.Errorf("a file that is not there: got %v", err)
	}
}

func TestSoftLimit(t *testing.T) {
	if limit, limited, err := softLimit("67108864\n"); limit != 60397974 || !limited || err != nil {
		t.Errorf("got %d, %v, %v", limit, limited, err)
	}
	if _, limited, err := softLimit("max\n"); limited || err != nil {
		t.Errorf("no limit: got %v, %v", limited, err)
	}
	if _, _, err := softLimit("many"); err == nil {
		t.Error("no number: no error")
	}
}

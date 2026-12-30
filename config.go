package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// config comes from environment variables. Every one is required: a missing or malformed value stops the
// start with the name of the variable, it is never replaced by a default. The values are in
// deploy/values.yaml for the cluster and in the task `dev` of mise.toml for a laptop.
type config struct {
	port        uint16
	metricsPort uint16
	logLevel    slog.Level
	// How long to keep serving after SIGTERM with /readyz failing, so that the endpoint is removed from
	// the Service before connections are refused.
	shutdownDelay time.Duration
	// Upper bound of a request, and of the requests still open when the delay is over.
	requestTimeout time.Duration
}

// lookup is os.LookupEnv; tests pass a map.
type lookup func(name string) (string, bool)

func readConfig(get lookup) (config, error) {
	port, portErr := parsed(get, "PORT", parsePort)
	metricsPort, metricsErr := parsed(get, "METRICS_PORT", parsePort)
	level, levelErr := parsed(get, "LOG_LEVEL", parseLevel)
	delay, delayErr := parsed(get, "SHUTDOWN_DELAY_SECS", parseSeconds)
	timeout, timeoutErr := parsed(get, "REQUEST_TIMEOUT_SECS", parseSeconds)
	if err := errors.Join(portErr, metricsErr, levelErr, delayErr, timeoutErr); err != nil {
		return config{}, err
	}
	if port == metricsPort {
		return config{}, fmt.Errorf("PORT and METRICS_PORT are both %d: the two listeners need different ports", port)
	}
	return config{port: port, metricsPort: metricsPort, logLevel: level, shutdownDelay: delay, requestTimeout: timeout}, nil
}

// setting returns the value of a variable, or the content of the file that <name>_FILE names. Use the
// file for secrets, and never put a secret into an error.
func setting(get lookup, name string) (string, error) {
	value, hasValue := get(name)
	path, hasFile := get(name + "_FILE")
	switch {
	case hasValue && hasFile:
		return "", fmt.Errorf("both %s and %s_FILE are set", name, name)
	case hasValue:
		return value, nil
	case hasFile:
		content, err := os.ReadFile(path) //nolint:gosec // the platform names the file, no client does
		if err != nil {
			return "", fmt.Errorf("read what %s_FILE names: %w", name, err)
		}
		return strings.TrimRight(string(content), "\r\n"), nil
	default:
		return "", fmt.Errorf("environment variable %s is not set, and neither is %s_FILE", name, name)
	}
}

func parsed[T any](get lookup, name string, parse func(string) (T, error)) (T, error) {
	var none T
	text, err := setting(get, name)
	if err != nil {
		return none, err
	}
	value, err := parse(text)
	if err != nil {
		return none, fmt.Errorf("environment variable %s=%q is invalid: %w", name, text, err)
	}
	return value, nil
}

func parsePort(text string) (uint16, error) {
	port, err := strconv.ParseUint(text, 10, 16)
	return uint16(port), err
}

func parseSeconds(text string) (time.Duration, error) {
	seconds, err := strconv.ParseUint(text, 10, 16)
	return time.Duration(seconds) * time.Second, err
}

func parseLevel(text string) (slog.Level, error) {
	var level slog.Level
	err := level.UnmarshalText([]byte(text))
	return level, err
}

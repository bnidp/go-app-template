package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

// A larger body is refused with 413.
const maxBodyBytes = 1 << 20

// newHandler has all routes. /healthz and /readyz are for the kubelet; replace /v1/hello with the app's own.
func newHandler(ready *atomic.Bool, m metrics, requestTimeout time.Duration) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.HandleFunc("GET /readyz", readyz(ready))
	mux.HandleFunc("GET /v1/hello", hello)
	mux.HandleFunc("POST /v1/hello", greet)

	limited := http.MaxBytesHandler(logPanic(mux), maxBodyBytes)
	// Answers 503, which a canary has to see. Handlers get a context that ends at the same time.
	return observe(mux, m, leaveWhileDraining(ready, http.TimeoutHandler(limited, requestTimeout, `{"error":"timeout"}`)))
}

// leaveWhileDraining closes a connection after its answer once the app shuts down, so that clients that keep
// theirs, like the gateway, are gone before the listener is. Not SetKeepAlivesEnabled: that also closes idle
// connections at once, where a request may be on its way.
func leaveWhileDraining(ready *atomic.Bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			w.Header().Set("Connection", "close")
		}
		next.ServeHTTP(w, r)
	})
}

// healthz: the process answers. It asks no other system: a restart would not repair that one.
func healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// readyz fails while the app shuts down, so that the endpoint leaves the Service.
func readyz(ready *atomic.Bool) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if ready.Load() {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}
}

type message struct {
	Message string `json:"message"`
}

type greeting struct {
	Name string `json:"name"`
}

func hello(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, http.StatusOK, message{Message: "hello"})
}

func greet(w http.ResponseWriter, r *http.Request) {
	var input greeting
	if !readJSON(w, r, &input) {
		return
	}
	writeJSON(w, r, http.StatusOK, message{Message: "hello " + input.Name})
}

type problem struct {
	Error string `json:"error"`
}

// readJSON answers the request itself and returns false when the body is not what the route expects. The
// client is not told the decoder's error: it names our types.
func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(into)
	if err == nil {
		if _, trailing := decoder.Token(); !errors.Is(trailing, io.EOF) {
			err = errors.New("more than one JSON value")
		}
	}
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return true
	case errors.As(err, &tooLarge):
		writeJSON(w, r, http.StatusRequestEntityTooLarge, problem{Error: "the body is too large"})
	case errors.Is(err, os.ErrDeadlineExceeded):
		writeJSON(w, r, http.StatusRequestTimeout, problem{Error: "the body took too long"})
	default:
		loggerFrom(r.Context()).Info("body refused", "error", err.Error())
		writeJSON(w, r, http.StatusBadRequest, problem{Error: "the body is not the JSON this route expects"})
	}
	return false
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		loggerFrom(r.Context()).Warn("answer not written", "error", err.Error())
	}
}

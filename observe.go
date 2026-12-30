package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"time"
)

// observe is around everything else: it counts, measures and logs every answer, also a timeout, a panic
// and an unknown path.
func observe(mux *http.ServeMux, m metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		route := routeOf(mux, r)
		logger := slog.With("request_id", requestID(r.Header))
		ctx, span := startSpan(r, route)
		defer span.End()
		if id := span.SpanContext().TraceID(); id.IsValid() {
			logger = logger.With("trace_id", id.String())
		}
		answer := &recorder{ResponseWriter: w, status: http.StatusOK}

		serveOrFail(answer, r.WithContext(withLogger(ctx, logger)), next)

		if errors.Is(r.Context().Err(), context.Canceled) {
			logger.Info("the client went away", "method", methodLabel(r.Method), "route", route)
			return // nobody was answered, and it is no error of the app
		}
		duration := time.Since(start)
		m.count(r.Method, route, answer.status, duration)
		setStatus(span, answer.status)
		// The path and the query are the client's and can hold secrets: only the template is logged.
		logger.Log(r.Context(), levelOf(route, answer.status), "request",
			"method", methodLabel(r.Method), "route", route, "status", answer.status, "seconds", duration.Seconds())
	})
}

// logPanic goes around the routes, where the stack still is that of the handler.
func logPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if cause := recover(); cause != nil {
				loggerFrom(r.Context()).Error("panic", "cause", fmt.Sprint(cause), "stack", string(debug.Stack()))
				panic(cause)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// serveOrFail turns a panic into a 500 instead of a closed connection that nobody counts.
func serveOrFail(answer *recorder, r *http.Request, next http.Handler) {
	defer func() {
		if recover() != nil {
			writeJSON(answer, r, http.StatusInternalServerError, problem{Error: "internal error"})
		}
	}()
	next.ServeHTTP(answer, r)
}

func levelOf(route string, status int) slog.Level {
	switch {
	case isProbe(route):
		return slog.LevelDebug
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func isProbe(route string) bool { return route == "/healthz" || route == "/readyz" }

// routeOf returns the template, like /v1/notes/{id}, without the method that Go puts in front of it.
func routeOf(mux *http.ServeMux, r *http.Request) string {
	_, pattern := mux.Handler(r)
	if pattern == "" {
		return "unmatched"
	}
	return pattern[strings.Index(pattern, "/"):]
}

var fitForLog = regexp.MustCompile(`^[!-~]{1,64}$`)

// requestID returns the ID the gateway gave the request, or a new one when there is none fit for a log.
func requestID(header http.Header) string {
	if id := header.Get("X-Request-Id"); fitForLog.MatchString(id) {
		return id
	}
	return rand.Text()
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap is for http.ResponseController.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

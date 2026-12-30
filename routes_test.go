package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func send(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	answer := httptest.NewRecorder()
	handler.ServeHTTP(answer, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))
	return answer
}

func TestRoutes(t *testing.T) {
	var ready atomic.Bool
	ready.Store(true)
	handler := newHandler(&ready, newMetrics(), time.Second)
	for _, test := range []struct {
		method, path, body string
		status             int
		answer             string
	}{
		{"GET", "/healthz", "", 200, ""},
		{"GET", "/readyz", "", 200, ""},
		{"GET", "/v1/hello", "", 200, `{"message":"hello"}`},
		{"POST", "/v1/hello", `{"name":"Ada"}`, 200, `{"message":"hello Ada"}`},
		{"POST", "/v1/hello", `{"`, 400, `{"error":"the body is not the JSON this route expects"}`},
		{"POST", "/v1/hello", `{"name":"Ada"} {}`, 400, `{"error":"the body is not the JSON this route expects"}`},
		{"POST", "/v1/hello", `{"nickname":"Ada"}`, 400, `{"error":"the body is not the JSON this route expects"}`},
		{"POST", "/v1/hello", `{"name":"` + strings.Repeat("a", maxBodyBytes) + `"}`, 413, `{"error":"the body is too large"}`},
		{"GET", "/no-such-route", "", 404, "404 page not found"},
	} {
		answer := send(t, handler, test.method, test.path, test.body)
		if got := strings.TrimSpace(answer.Body.String()); answer.Code != test.status || got != test.answer {
			t.Errorf("%s %s: got %d %s, want %d %s", test.method, test.path, answer.Code, got, test.status, test.answer)
		}
	}

	if got := send(t, handler, "GET", "/healthz", "").Header().Get("Connection"); got != "" {
		t.Errorf("Connection before shutting down: got %q", got)
	}

	ready.Store(false)
	for path, status := range map[string]int{
		"/readyz": http.StatusServiceUnavailable, "/healthz": http.StatusOK, "/no-such-route": http.StatusNotFound,
	} {
		answer := send(t, handler, "GET", path, "")
		if got := answer.Header().Get("Connection"); answer.Code != status || got != "close" {
			t.Errorf("%s while shutting down: got %d, Connection %q", path, answer.Code, got)
		}
	}
}

func scrape(t *testing.T, m metrics) string {
	t.Helper()
	return send(t, m.handler(), "GET", "/metrics", "").Body.String()
}

func TestEveryAnswerIsCounted(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/things/{id}", hello)
	mux.HandleFunc("GET /slow", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic("the reason") })
	m := newMetrics()
	handler := observe(mux, m, http.TimeoutHandler(logPanic(mux), 50*time.Millisecond, ""))

	send(t, handler, "GET", "/v1/things/1", "")
	send(t, handler, "GET", "/v1/things/2", "")
	send(t, handler, "BREW", "/no-such-route", "")
	send(t, handler, "GET", "/slow", "")
	if body := send(t, handler, "GET", "/panic", "").Body.String(); strings.Contains(body, "reason") {
		t.Errorf("a client sees the panic: %s", body)
	}
	gone, leave := context.WithCancel(t.Context())
	leave()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(gone, "GET", "/slow", nil))

	text := scrape(t, m)
	for _, want := range []string{
		`http_requests_total{method="GET",route="/v1/things/{id}",status="200"} 2`,
		`http_requests_total{method="other",route="unmatched",status="404"} 1`,
		`http_requests_total{method="GET",route="/slow",status="503"} 1`,
		`http_requests_total{method="GET",route="/panic",status="500"} 1`,
		`http_request_duration_seconds_bucket{method="GET",route="/slow",status="503",le="+Inf"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing: %s", want)
		}
	}
	for _, not := range []string{"no-such-route", "BREW"} {
		if strings.Contains(text, not) {
			t.Errorf("a client made up the label value %s", not)
		}
	}
}

func TestRequestLog(t *testing.T) {
	var out bytes.Buffer
	before := slog.Default()
	slog.SetDefault(newLogger(&out, slog.LevelInfo))
	defer slog.SetDefault(before)

	var ready atomic.Bool
	request := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/hello?token=hidden", nil)
	request.Header.Set("X-Request-Id", "id-1")
	newHandler(&ready, newMetrics(), time.Second).ServeHTTP(httptest.NewRecorder(), request)

	var line struct {
		Timestamp time.Time `json:"timestamp"`
		Level     string    `json:"level"`
		Message   string    `json:"message"`
		RequestID string    `json:"request_id"`
		Route     string    `json:"route"`
	}
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if line.Timestamp.IsZero() || line.Level != "INFO" || line.Message != "request" || line.RequestID != "id-1" || line.Route != "/v1/hello" {
		t.Errorf("got %s", out.String())
	}
	if strings.Contains(out.String(), "hidden") {
		t.Errorf("the query is in the log: %s", out.String())
	}
}

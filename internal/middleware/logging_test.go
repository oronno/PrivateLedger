package middleware

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func TestLoggingMiddlewarePreservesBodiesAndLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := captureLogs(t)

	r := gin.New()
	r.Use(LoggingMiddleware())
	r.POST("/echo", func(c *gin.Context) {
		body, _ := io.ReadAll(c.Request.Body)
		c.String(http.StatusCreated, "echo:"+string(body))
	})
	r.GET("/missing", func(c *gin.Context) { c.JSON(http.StatusNotFound, gin.H{"error": "nope"}) })
	r.GET("/boom", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/echo?x=1", strings.NewReader(`{"names":["A"]}`)))

	// The handler must still see the request body after the middleware read it.
	if w.Code != http.StatusCreated || w.Body.String() != `echo:{"names":["A"]}` {
		t.Fatalf("response = %d %q", w.Code, w.Body.String())
	}
	out := logs.String()
	for _, want := range []string{"level=INFO", "method=POST", "path=/echo", `query="x=1"`, "status=201", `request_body="{\"names\":[\"A\"]}"`, "response_body="} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q:\n%s", want, out)
		}
	}

	logs.Reset()
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/missing", nil))
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("4xx should log at WARN: %s", logs.String())
	}

	logs.Reset()
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
	if !strings.Contains(logs.String(), "level=ERROR") {
		t.Errorf("5xx should log at ERROR: %s", logs.String())
	}
}

func TestLoggingMiddlewareSummarizesLargeBodies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := captureLogs(t)

	r := gin.New()
	r.Use(LoggingMiddleware())
	big := strings.Repeat("x", 2000)
	r.POST("/big", func(c *gin.Context) { c.String(http.StatusOK, big) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/big", strings.NewReader(big)))
	if w.Body.Len() != 2000 {
		t.Fatalf("response truncated: %d bytes", w.Body.Len())
	}
	out := logs.String()
	if !strings.Contains(out, "request_body_size=2000") || !strings.Contains(out, "response_body_size=2000") {
		t.Errorf("large bodies should be logged by size only:\n%s", out)
	}
	if strings.Contains(out, big) {
		t.Error("large body content should not be logged")
	}
}

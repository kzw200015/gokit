package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/go-cmp/cmp"

	"github.com/kzw200015/gokit/httpx/apierr"
)

func requestLogs(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var entries []map[string]any
	decoder := json.NewDecoder(logs)
	for decoder.More() {
		var entry map[string]any
		if err := decoder.Decode(&entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] != "request" {
			continue
		}
		if id, _ := entry["request_id"].(string); id == "" {
			t.Errorf("请求日志缺少 request_id: %v", entry)
		}
		delete(entry, "request_id")
		delete(entry, "time")
		delete(entry, "latency_ms")
		entries = append(entries, entry)
	}
	return entries
}

func TestRequestLog(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	srv := New(
		Config{},
		newJSONLogger(&logs),
		[]Mount{
			{
				Prefix: "/api",
				Register: func(api chi.Router, s *Server) {
					registerAuthAndProbe(api, s)
					api.Get("/panic", func(http.ResponseWriter, *http.Request) { panic("boom") })
				},
			},
			{
				Prefix: "/extra",
				Register: func(r chi.Router, _ *Server) {
					r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
				},
			},
			{
				Register: func(r chi.Router, _ *Server) {
					r.Get("/leaf", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
				},
			},
		},
		Options{SkipLogPaths: []string{"/api/livez", "/api/readyz"}},
	)

	if rec := serve(t, srv, http.MethodGet, "/api/items?secret=1", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("错误响应 status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if rec := serve(t, srv, http.MethodGet, "/api/panic", ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("panic 响应 status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if rec := serve(t, srv, http.MethodGet, "/api/missing", ""); rec.Code != http.StatusNotFound {
		t.Errorf("未命中后端前缀子路径 status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if rec := serve(t, srv, http.MethodGet, "/api", ""); rec.Code != http.StatusNotFound {
		t.Errorf("未命中后端前缀本身 status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if rec := serve(t, srv, http.MethodGet, "/extra/ping", ""); rec.Code != http.StatusOK {
		t.Errorf("extra route status = %d, want %d", rec.Code, http.StatusOK)
	}
	if rec := serve(t, srv, http.MethodGet, "/leaf", ""); rec.Code != http.StatusOK {
		t.Errorf("leaf route status = %d, want %d", rec.Code, http.StatusOK)
	}
	serve(t, srv, http.MethodGet, "/api/livez", "")
	serve(t, srv, http.MethodGet, "/api/readyz", "")
	serve(t, srv, http.MethodGet, "/assets/app.js", "")

	entry := func(route, path string, status float64) map[string]any {
		return map[string]any{
			"level": "INFO", "msg": "request", "method": http.MethodGet,
			"route": route, "path": path, "status": status,
		}
	}
	want := []map[string]any{
		entry("/api/items", "/api/items", http.StatusUnauthorized),
		entry("/api/panic", "/api/panic", http.StatusInternalServerError),
		entry("/api/*", "/api/missing", http.StatusNotFound),
		entry("/api", "/api", http.StatusNotFound),
		entry("/extra/ping", "/extra/ping", http.StatusOK),
		entry("/leaf", "/leaf", http.StatusOK),
	}
	if diff := cmp.Diff(want, requestLogs(t, &logs)); diff != "" {
		t.Errorf("请求日志 (-want +got):\n%s", diff)
	}
}

func TestRequestLogPathRedactor(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	srv := New(
		Config{},
		newJSONLogger(&logs),
		[]Mount{{
			Prefix: "/secret",
			Register: func(r chi.Router, _ *Server) {
				r.Get("/{token}/ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
			},
		}},
		Options{
			PathRedactor: func(p string) string {
				if rest, ok := strings.CutPrefix(p, "/secret/"); ok {
					if _, after, hasSlash := strings.Cut(rest, "/"); hasSlash {
						return "/secret/{token}/" + after
					}
				}
				return p
			},
		},
	)

	if rec := serve(t, srv, http.MethodGet, "/secret/s3cret/ping", ""); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	want := []map[string]any{{
		"level": "INFO", "msg": "request", "method": http.MethodGet,
		"route": "/secret/{token}/ping", "path": "/secret/{token}/ping", "status": float64(http.StatusOK),
	}}
	if diff := cmp.Diff(want, requestLogs(t, &logs)); diff != "" {
		t.Errorf("脱敏后的请求日志 (-want +got):\n%s", diff)
	}
}

func TestRequestIDCleansMultipartFiles(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "example.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("upload")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	original := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/upload", &body)
	original.Header.Set("Content-Type", writer.FormDataContentType())

	srv := New(Config{}, slog.New(slog.DiscardHandler), []Mount{{
		Register: func(r chi.Router, s *Server) {
			r.Post("/api/upload", s.Handle(func(_ http.ResponseWriter, r *http.Request) error {
				if err := r.ParseMultipartForm(0); err != nil {
					return err
				}
				return apierr.ErrBadRequest
			}))
		},
	}}, Options{})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, original)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("上传响应 status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	remaining, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Errorf("上传结束后仍有临时文件：%v", remaining)
	}
}

func TestRequestLogRootMount404AndAbort(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	srv := New(Config{}, newJSONLogger(&logs), []Mount{{
		Register: func(r chi.Router, s *Server) {
			r.Get("/stream", s.Handle(func(w http.ResponseWriter, _ *http.Request) error {
				w.WriteHeader(http.StatusOK)
				return apierr.ErrBadRequest
			}))
		},
	}}, Options{})

	// 纯后端根挂载（UI == nil 且无前缀）404 也必须记录访问日志
	if rec := serve(t, srv, http.MethodGet, "/missing", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}

	// 流式响应提交后 abort（panic ErrAbortHandler）仍须记录访问日志
	func() {
		defer func() { _ = recover() }()
		serve(t, srv, http.MethodGet, "/stream", "")
	}()

	got := requestLogs(t, &logs)
	want := []map[string]any{
		{"level": "INFO", "msg": "request", "method": http.MethodGet, "route": "", "path": "/missing", "status": float64(http.StatusNotFound)},
		{"level": "INFO", "msg": "request", "method": http.MethodGet, "route": "/stream", "path": "/stream", "status": float64(http.StatusOK)},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("请求日志 (-want +got):\n%s", diff)
	}
}

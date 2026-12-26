package health_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/kzw200015/gokit/health"
	"github.com/kzw200015/gokit/server"
	"github.com/kzw200015/gokit/testutil"
)

type fakePinger struct {
	err error
}

func (f *fakePinger) Ping(context.Context) error { return f.err }

func TestLivezAndReadyz(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	log := testutil.NewJSONLogger(&logs)
	pinger := &fakePinger{}
	h := health.NewHandler(pinger, log)

	srv := server.New(server.DefaultConfig(), log, []server.Mount{{
		Prefix: "/api",
		Register: func(r chi.Router, s *server.Server) {
			r.Get("/livez", s.Handle(h.Livez))
			r.Get("/readyz", s.Handle(h.Readyz))
		},
	}}, server.Options{SkipLogPaths: []string{"/api/livez", "/api/readyz"}})

	if rec := testutil.Serve(t, srv, http.MethodGet, "/api/livez", ""); rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("livez = (%d, %q), want (200, ok)", rec.Code, rec.Body.String())
	}
	if rec := testutil.Serve(t, srv, http.MethodGet, "/api/readyz", ""); rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("readyz ok = (%d, %q), want (200, ok)", rec.Code, rec.Body.String())
	}

	pinger.err = errors.New("connection refused")
	if rec := testutil.Serve(t, srv, http.MethodGet, "/api/readyz", ""); rec.Code != http.StatusServiceUnavailable || rec.Body.String() != "database unavailable" {
		t.Fatalf("readyz fail = (%d, %q), want (503, database unavailable)", rec.Code, rec.Body.String())
	}
	entry := testutil.DecodeErrorLogEntry(t, logs.String())
	if entry.Route != "/api/readyz" || entry.Error != "ping database: connection refused" {
		t.Errorf("error log entry = %+v", entry)
	}
}

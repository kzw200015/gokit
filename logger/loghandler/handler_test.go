package loghandler_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/kzw200015/gokit/logger"
	"github.com/kzw200015/gokit/logger/loghandler"
	"github.com/kzw200015/gokit/server"
	"github.com/kzw200015/gokit/testutil"
)

func TestHandlerListAndClear(t *testing.T) {
	t.Parallel()

	buf := logger.NewBuffer(10, slog.LevelInfo)
	log := slog.New(logger.NewContextHandler(buf.Handler()))
	h := loghandler.New(buf)
	srv := server.New(server.DefaultConfig(), slog.New(slog.DiscardHandler), []server.Mount{{
		Prefix: "/api",
		Register: func(r chi.Router, s *server.Server) {
			r.Get("/logs", s.Handle(h.List))
			r.Delete("/logs", s.Handle(h.Clear))
		},
	}}, server.Options{})

	log.Info("hello", "k", "v")

	_, _, data := testutil.CallAPI(t, srv, http.MethodGet, "/api/logs", "", http.StatusOK)
	var snap logger.Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 1 || snap.Entries[0].Message != "hello" {
		t.Fatalf("snapshot = %+v, want 1 entry with message hello", snap)
	}

	testutil.CallAPI(t, srv, http.MethodDelete, "/api/logs", "", http.StatusOK)
	_, _, data = testutil.CallAPI(t, srv, http.MethodGet, "/api/logs", "", http.StatusOK)
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 0 {
		t.Fatalf("after clear len(entries) = %d, want 0", len(snap.Entries))
	}
}

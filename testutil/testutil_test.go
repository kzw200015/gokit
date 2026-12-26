package testutil_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/kzw200015/gokit/background"
	"github.com/kzw200015/gokit/testutil"
)

func TestAssertJSONPreservesLargeInt64Precision(t *testing.T) {
	t.Parallel()

	type row struct {
		ID int64 `json:"id"`
	}
	testutil.AssertJSON(t, row{ID: 9007199254740993}, `{"id": 9007199254740993}`)
}

func TestFakeTransportDoesNotMutateCallerMap(t *testing.T) {
	t.Parallel()

	responses := map[string][]testutil.FakeResponse{
		"/ping": {
			testutil.JSONResponse([]byte(`{"n":1}`)),
			testutil.JSONResponse([]byte(`{"n":2}`)),
		},
	}

	ft1 := testutil.NewFakeTransport(t, responses)
	ft2 := testutil.NewFakeTransport(t, responses)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com/ping", nil)

	resp1, err := ft1.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp1.Body.Close()

	// 调用方原 map 和第二个实例均不受 ft1 消费影响
	if len(responses["/ping"]) != 2 {
		t.Fatalf("caller responses map mutated: len = %d, want 2", len(responses["/ping"]))
	}
	resp2, err := ft2.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if ft2.TotalCalls() != 1 {
		t.Fatalf("ft2 TotalCalls = %d, want 1", ft2.TotalCalls())
	}
}

type starterFunc func() error

func (f starterFunc) Start() error { return f() }

func TestLockedBufferAndStartBackground(t *testing.T) {
	t.Parallel()

	var buf testutil.LockedBuffer
	log := testutil.SlogTo(&buf)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { log.Info("concurrent") })
	}
	wg.Wait()
	if buf.String() == "" {
		t.Fatal("LockedBuffer is empty")
	}

	synctest.Test(t, func(t *testing.T) {
		bg := background.NewManager()
		started := make(chan struct{})
		stop := testutil.StartBackground(t, bg, starterFunc(func() error {
			return bg.Add("worker", func(ctx context.Context) {
				close(started)
				<-ctx.Done()
			})
		}))
		<-started
		stop()
	})
}

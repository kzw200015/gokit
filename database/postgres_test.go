package database_test

import (
	"testing"
	"time"

	"github.com/kzw200015/gokit/database"
	"github.com/kzw200015/gokit/database/dbtest"
	"github.com/kzw200015/gokit/testutil"
)

func TestUTCPtr(t *testing.T) {
	t.Parallel()

	if got := database.UTCPtr(nil); got != nil {
		t.Fatalf("UTCPtr(nil) = %v, want nil", got)
	}

	loc := time.FixedZone("UTC+8", 8*3600)
	in := time.Date(2026, 6, 1, 12, 30, 0, 0, loc)
	got := database.UTCPtr(&in)
	if got == nil {
		t.Fatal("UTCPtr returned nil")
	}
	if got.Location() != time.UTC {
		t.Errorf("location = %v, want UTC", got.Location())
	}
	if !got.Equal(in) {
		t.Errorf("time = %v, want equal to %v", *got, in)
	}
}

func TestDBTestQueryJSON(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)

	testutil.AssertJSON(t, dbtest.QueryJSON(t, pool, `SELECT key FROM leases`), `[]`)

	if _, err := pool.Exec(t.Context(), `INSERT INTO leases (key, token, expires_at) VALUES ('k1', 1, now()), ('k2', 2, now())`); err != nil {
		t.Fatal(err)
	}
	testutil.AssertJSON(t, dbtest.QueryJSON(t, pool, `SELECT key, token FROM leases ORDER BY token`), `[
		{"key": "k1", "token": 1},
		{"key": "k2", "token": 2}
	]`)
}

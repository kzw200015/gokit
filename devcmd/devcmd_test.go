package devcmd

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestNormalizeTestArgs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		args      []string
		wantArgs  []string
		wantShort bool
	}{
		{"empty", nil, []string{"./..."}, false},
		{"race only", []string{"-race"}, []string{"-race", "./..."}, false},
		{"value flag without pkg", []string{"-run", "TestFoo", "-short"}, []string{"-run", "TestFoo", "-short", "./..."}, true},
		{"double dash flags and shuffle", []string{"--run", "TestFoo", "-shuffle", "on", "--short=1"}, []string{"--run", "TestFoo", "-shuffle", "on", "--short=1", "./..."}, true},
		{"test.short recognized", []string{"-test.short", "-list", "."}, []string{"-test.short", "-list", ".", "./..."}, true},
		{"explicit pkg preserved", []string{"-race", "./internal/app"}, []string{"-race", "./internal/app"}, false},
		{"insert before double dash", []string{"-race", "--", "-v"}, []string{"-race", "./...", "--", "-v"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotArgs, gotShort := normalizeTestArgs(tt.args)
			if gotShort != tt.wantShort {
				t.Errorf("short = %v, want %v", gotShort, tt.wantShort)
			}
			if diff := cmp.Diff(tt.wantArgs, gotArgs); diff != "" {
				t.Errorf("args (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCleanPgDumpOutput(t *testing.T) {
	t.Parallel()

	raw := `\restrict abc123
--
-- PostgreSQL database dump
--

SET statement_timeout = 0;
SELECT pg_catalog.set_config('search_path', '', false);

CREATE TABLE public.items (
    id bigint NOT NULL
);


-- Name: items; Type: CONSTRAINT
ALTER TABLE ONLY public.items ADD CONSTRAINT items_pkey PRIMARY KEY (id);

\unrestrict abc123
`
	want := `CREATE TABLE public.items (
    id bigint NOT NULL
);

ALTER TABLE ONLY public.items ADD CONSTRAINT items_pkey PRIMARY KEY (id);
`
	if got := cleanPgDumpOutput(raw); got != want {
		t.Errorf("cleanPgDumpOutput (-want +got):\n%s", cmp.Diff(want, got))
	}
}

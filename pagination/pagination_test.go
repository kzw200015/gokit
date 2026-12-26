package pagination_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kzw200015/gokit/pagination"
	"github.com/kzw200015/gokit/testutil"
)

func TestParams(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		params pagination.Params
		want   pagination.Params
		offset int32
	}{
		{pagination.Params{}, pagination.Params{Page: 1, PageSize: 20}, 0},
		{pagination.Params{Page: 3}, pagination.Params{Page: 3, PageSize: 20}, 40},
		{pagination.Params{Page: 2, PageSize: 10}, pagination.Params{Page: 2, PageSize: 10}, 10},
		{pagination.Params{PageSize: 1}, pagination.Params{Page: 1, PageSize: 1}, 0},
		{pagination.Params{Page: pagination.MaxPage, PageSize: pagination.MaxPageSize}, pagination.Params{Page: 100000, PageSize: 200}, 19999800},
	} {
		params := tt.params
		if err := params.Validate(); err != nil {
			t.Fatalf("Validate(%+v): %v", tt.params, err)
		}
		if diff := cmp.Diff(tt.want, params); diff != "" {
			t.Errorf("分页参数 (-want +got):\n%s", diff)
		}
		if got := params.Offset(); got != tt.offset {
			t.Errorf("%+v 的偏移 = %d, want %d", params, got, tt.offset)
		}
	}
}

func TestParamsInvalid(t *testing.T) {
	t.Parallel()
	for _, params := range []pagination.Params{{Page: -1}, {Page: pagination.MaxPage + 1}} {
		testutil.AssertAppError(t, params.Validate(), http.StatusBadRequest, "页码必须是 1 到 100000 之间的整数")
	}
	for _, params := range []pagination.Params{{PageSize: -1}, {PageSize: pagination.MaxPageSize + 1}} {
		testutil.AssertAppError(t, params.Validate(), http.StatusBadRequest, "每页条数必须是 1 到 200 之间的整数")
	}
}

func TestPageJSON(t *testing.T) {
	t.Parallel()
	params := pagination.Params{Page: 2, PageSize: 10}
	for _, tt := range []struct {
		items []int
		total int64
		want  string
	}{
		{nil, 0, `{"items":[],"total":0,"page":2,"pageSize":10}`},
		{[]int{11, 12}, 12, `{"items":[11,12],"total":12,"page":2,"pageSize":10}`},
	} {
		b, err := json.Marshal(pagination.New(tt.items, tt.total, params))
		if err != nil {
			t.Fatal(err)
		}
		testutil.AssertJSON(t, b, tt.want)
	}
}

func TestFromJSON(t *testing.T) {
	t.Parallel()
	type item struct {
		Name string `json:"name"`
	}
	params := pagination.Params{Page: 1, PageSize: 20}

	got, err := pagination.FromJSON([]byte(`[{"name":"a"},{"name":"b"}]`), 2, params, func(it *item) {
		it.Name = "norm:" + it.Name
	})
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if diff := cmp.Diff(pagination.Page[item]{
		Items:    []item{{Name: "norm:a"}, {Name: "norm:b"}},
		Total:    2,
		Page:     1,
		PageSize: 20,
	}, got); diff != "" {
		t.Errorf("FromJSON (-want +got):\n%s", diff)
	}

	// nil normalize 与 JSON null 均安全返回空切片
	empty, err := pagination.FromJSON[item]([]byte(`null`), 0, params, nil)
	if err != nil {
		t.Fatalf("FromJSON null: %v", err)
	}
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Errorf("empty.Items = %#v, want non-nil empty slice", empty.Items)
	}

	if _, err := pagination.FromJSON[item]([]byte(`{invalid`), 0, params, nil); err == nil {
		t.Error("expected error on invalid json")
	}
}

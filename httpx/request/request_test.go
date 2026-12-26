package request_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kzw200015/gokit/httpx/request"
	"github.com/kzw200015/gokit/pagination"
	"github.com/kzw200015/gokit/testutil"
)

type sampleReq struct {
	Name string `json:"name"`
}

func (r *sampleReq) Validate() error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return request.InvalidParam("名称不能为空")
	}
	return nil
}

func TestBindJSON(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(`{"name":"  hello  "}`))
	got, err := request.BindJSON[sampleReq](req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "hello" {
		t.Errorf("Name = %q, want %q", got.Name, "hello")
	}

	// 非法 JSON 与多余尾部均返回 400
	for _, body := range []string{``, `{"name":`, `{"name":"a"}{"name":"b"}`} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(body))
		_, err := request.BindJSON[sampleReq](r)
		testutil.AssertAppError(t, err, http.StatusBadRequest, "请求参数错误")
	}

	// 超出 MaxBytesReader 限制返回 413
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(`{"name":"way too long"}`))
	r.Body = http.MaxBytesReader(httptest.NewRecorder(), r.Body, 8)
	_, err = request.BindJSON[sampleReq](r)
	testutil.AssertAppError(t, err, http.StatusRequestEntityTooLarge, "请求体过大")
}

func TestPathParamAndPathID(t *testing.T) {
	t.Parallel()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/items/42", nil)
	r.SetPathValue("id", "42")
	if got := request.PathParam(r, "id"); got != "42" {
		t.Errorf("PathParam = %q, want %q", got, "42")
	}
	id, err := request.PathID(r, "id", "条目 ID 不合法")
	if err != nil || id != 42 {
		t.Fatalf("PathID = (%d, %v), want (42, nil)", id, err)
	}

	for _, raw := range []string{"", "0", "-1", "abc"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/items/"+raw, nil)
		r.SetPathValue("id", raw)
		_, err := request.PathID(r, "id", "条目 ID 不合法")
		testutil.AssertAppError(t, err, http.StatusBadRequest, "条目 ID 不合法")
	}
}

func TestQueryHelpers(t *testing.T) {
	t.Parallel()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/items?keyword=%20go%20&count=7&deptId=100&catId=25&active=true", nil)
	if got := request.QueryString(r, "keyword"); got != "go" {
		t.Errorf("QueryString = %q, want %q", got, "go")
	}
	if got := request.QueryString(r, "missing"); got != "" {
		t.Errorf("missing QueryString = %q, want empty", got)
	}

	count, err := request.QueryInt(r, "count", 1, "数量错误")
	if err != nil || count != 7 {
		t.Fatalf("QueryInt = (%d, %v), want (7, nil)", count, err)
	}
	defCount, err := request.QueryInt(r, "missing", 5, "数量错误")
	if err != nil || defCount != 5 {
		t.Fatalf("default QueryInt = (%d, %v), want (5, nil)", defCount, err)
	}

	deptID, err := request.QueryInt64(r, "deptId", 0, "部门 ID 格式错误")
	if err != nil || deptID != 100 {
		t.Fatalf("QueryInt64 = (%d, %v), want (100, nil)", deptID, err)
	}
	defDept, err := request.QueryInt64(r, "missing", 9, "部门 ID 格式错误")
	if err != nil || defDept != 9 {
		t.Fatalf("default QueryInt64 = (%d, %v), want (9, nil)", defDept, err)
	}

	catID, err := request.QueryOptionalInt64(r, "catId", "分类 ID 格式错误")
	if err != nil || catID == nil || *catID != 25 {
		t.Fatalf("QueryOptionalInt64 = (%v, %v), want (25, nil)", catID, err)
	}
	missingCat, err := request.QueryOptionalInt64(r, "missing", "分类 ID 格式错误")
	if err != nil || missingCat != nil {
		t.Fatalf("missing QueryOptionalInt64 = (%v, %v), want (nil, nil)", missingCat, err)
	}

	active, err := request.QueryBool(r, "active", "布尔参数错误")
	if err != nil || !active {
		t.Fatalf("QueryBool = (%v, %v), want (true, nil)", active, err)
	}
	missingBool, err := request.QueryBool(r, "missing", "布尔参数错误")
	if err != nil || missingBool {
		t.Fatalf("missing QueryBool = (%v, %v), want (false, nil)", missingBool, err)
	}

	bad := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/items?count=abc&deptId=1.5&catId=x&active=yes", nil)
	_, err = request.QueryInt(bad, "count", 0, "数量错误")
	testutil.AssertAppError(t, err, http.StatusBadRequest, "数量错误")
	_, err = request.QueryInt64(bad, "deptId", 0, "部门 ID 格式错误")
	testutil.AssertAppError(t, err, http.StatusBadRequest, "部门 ID 格式错误")
	_, err = request.QueryOptionalInt64(bad, "catId", "分类 ID 格式错误")
	testutil.AssertAppError(t, err, http.StatusBadRequest, "分类 ID 格式错误")
	_, err = request.QueryBool(bad, "active", "布尔参数错误")
	testutil.AssertAppError(t, err, http.StatusBadRequest, "布尔参数错误")
}

func TestPagination(t *testing.T) {
	t.Parallel()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/items?page=2&pageSize=10", nil)
	got, err := request.Pagination(r)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(pagination.Params{Page: 2, PageSize: 10}, got); diff != "" {
		t.Errorf("Pagination (-want +got):\n%s", diff)
	}

	bad := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/items?page=abc", nil)
	_, err = request.Pagination(bad)
	testutil.AssertAppError(t, err, http.StatusBadRequest, "页码必须是 1 到 100000 之间的整数")
}

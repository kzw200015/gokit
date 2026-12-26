// Package testutil 提供与业务无关的测试断言、HTTP 契约测试辅助、回放桩与并发测试工具。
// 比较结构体、切片和 map 直接用 cmp.Diff（github.com/google/go-cmp），这里只放它覆盖不到的。
package testutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kzw200015/gokit/httpx/apierr"
)

// AssertAppError 断言 err 是给定状态码与提示的 *apierr.Error。
func AssertAppError(t testing.TB, err error, status int, message string) {
	t.Helper()
	appErr, ok := errors.AsType[*apierr.Error](err)
	if !ok || appErr.HTTPStatus != status || appErr.Message != message {
		t.Errorf("err = %v, want %d %q", err, status, message)
	}
}

// AssertJSON 把 got 编码成 JSON，与 want 按语义比较：字段名与值都要一致，不管字段顺序与空白；不一致时输出逐字段的差异。
// 使用 json.Number 解码数字，避免超过 2^53 的 int64 ID 丢失精度。
// got 是 []byte 或 json.RawMessage 时当作已经编码好的 JSON（例如响应体）。
func AssertJSON(t testing.TB, got any, want string) {
	t.Helper()
	var b []byte
	switch v := got.(type) {
	case []byte:
		b = v
	case json.RawMessage:
		b = v
	default:
		var err error
		if b, err = json.Marshal(got); err != nil {
			t.Fatal(err)
		}
	}
	g, err := decodeJSONValue(b)
	if err != nil {
		t.Fatalf("got is not valid JSON: %s (%v)", b, err)
	}
	w, err := decodeJSONValue([]byte(want))
	if err != nil {
		t.Fatalf("want is not valid JSON: %v", err)
	}
	if diff := cmp.Diff(w, g); diff != "" {
		t.Errorf("JSON mismatch (-want +got):\n%s", diff)
	}
}

func decodeJSONValue(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// Static 返回始终产出固定值 v 的无锁读取回调，供测试替代动态配置快照或提供者。
func Static[T any](v T) func() T {
	return func() T { return v }
}

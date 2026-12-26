// Package request 显式解析路径、查询参数，解码校验 JSON 请求体，以及流式读取 multipart 文件上传。
// 校验失败时返回 apierr.ErrBadRequest，由全局错误处理器转换为统一响应。
package request

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/kzw200015/gokit/httpx/apierr"
	"github.com/kzw200015/gokit/pagination"
)

// validatable 约束 JSON 请求类型：*T 必须实现 Validate，遇到第一个不合法的参数即返回错误。
// Validate 中也可以规整参数，例如去除首尾空格、为未传的参数填默认值。
type validatable[T any] interface {
	*T
	Validate() error
}

// BindJSON 解码 JSON 请求体并校验：
//
//	req, err := request.BindJSON[createItemRequest](r)
//
// 请求体超过 BodyLimit 时返回 413，JSON 格式错误或含多余尾部内容返回 400。
func BindJSON[T any, P validatable[T]](r *http.Request) (*T, error) {
	var req T
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, apierr.ErrRequestEntityTooLarge
		}
		return nil, apierr.ErrBadRequest.Wrap(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, apierr.ErrRequestEntityTooLarge
		}
		return nil, apierr.ErrBadRequest
	}
	if err := P(&req).Validate(); err != nil {
		return nil, err
	}
	return &req, nil
}

// PathParam 读取路径参数（chi/v5 匹配路由后会自动写入标准库 r.PathValue）。
func PathParam(r *http.Request, name string) string {
	return r.PathValue(name)
}

// PathID 解析路径参数为正整数 ID，不合法时按 message 返回 400。
func PathID(r *http.Request, name, message string) (int64, error) {
	id, err := strconv.ParseInt(PathParam(r, name), 10, 64)
	if err != nil || id <= 0 {
		return 0, InvalidParam(message)
	}
	return id, nil
}

// QueryString 解析字符串查询参数并去除首尾空白；未传时返回空串。
func QueryString(r *http.Request, name string) string {
	return strings.TrimSpace(r.URL.Query().Get(name))
}

// QueryInt 解析整数查询参数；未传或为空时返回 defaultVal，无法解析为整数时按 message 返回 400。
func QueryInt(r *http.Request, name string, defaultVal int, message string) (int, error) {
	raw := QueryString(r, name)
	if raw == "" {
		return defaultVal, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, InvalidParam(message)
	}
	return v, nil
}

// QueryInt64 解析 64 位整数查询参数；未传或为空时返回 defaultVal，无法解析时按 message 返回 400。
func QueryInt64(r *http.Request, name string, defaultVal int64, message string) (int64, error) {
	raw := QueryString(r, name)
	if raw == "" {
		return defaultVal, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, InvalidParam(message)
	}
	return v, nil
}

// QueryOptionalInt64 解析可选的 64 位整数查询参数；未传或为空时返回 nil，无法解析时按 message 返回 400。
func QueryOptionalInt64(r *http.Request, name, message string) (*int64, error) {
	raw := QueryString(r, name)
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, InvalidParam(message)
	}
	return &v, nil
}

// QueryBool 解析布尔查询参数；未传或为空时返回 false，无法解析时按 message 返回 400。
func QueryBool(r *http.Request, name, message string) (bool, error) {
	raw := QueryString(r, name)
	if raw == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, InvalidParam(message)
	}
	return v, nil
}

// Pagination 显式解析并校验 page / pageSize 查询参数。
func Pagination(r *http.Request) (pagination.Params, error) {
	page, err := QueryInt(r, "page", 0, pagination.InvalidPageMessage())
	if err != nil {
		return pagination.Params{}, err
	}
	pageSize, err := QueryInt(r, "pageSize", 0, pagination.InvalidPageSizeMessage())
	if err != nil {
		return pagination.Params{}, err
	}
	params := pagination.Params{Page: page, PageSize: pageSize}
	if err := params.Validate(); err != nil {
		return pagination.Params{}, err
	}
	return params, nil
}

// InvalidParam 构造参数校验失败的错误，message 会直接展示给用户。
func InvalidParam(message string) error {
	return apierr.ErrBadRequest.WithMessage(message)
}

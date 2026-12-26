// Package pagination 定义各领域共用的分页参数与泛型分页结果，不依赖 HTTP 路由或数据库。
package pagination

import (
	"encoding/json"
	"fmt"

	"github.com/kzw200015/gokit/httpx/apierr"
)

const (
	// DefaultPageSize 未传 pageSize 时的每页条数。
	DefaultPageSize = 20
	// MaxPageSize 每页条数上限，避免一次取回过多数据。
	MaxPageSize = 200
	// MaxPage 页码上限，与 MaxPageSize 一起把 offset 限制在 int32 范围内。
	MaxPage = 100000
)

// InvalidPageMessage 返回页码超界或格式错误时统一展示给用户的提示。
func InvalidPageMessage() string {
	return fmt.Sprintf("页码必须是 1 到 %d 之间的整数", MaxPage)
}

// InvalidPageSizeMessage 返回每页条数超界或格式错误时统一展示给用户的提示。
func InvalidPageSizeMessage() string {
	return fmt.Sprintf("每页条数必须是 1 到 %d 之间的整数", MaxPageSize)
}

// Params 页码从 1 开始；未传或为 0 时用第 1 页、每页 DefaultPageSize 条。
// handler 经 request.Pagination 解析，service 也使用同一份参数，不传递自行计算的 offset。
type Params struct {
	Page     int
	PageSize int
}

// Validate 填默认值并校验范围。限制页码和页大小，避免超大查询与 offset 溢出。
func (p *Params) Validate() error {
	if p.Page == 0 {
		p.Page = 1
	}
	if p.PageSize == 0 {
		p.PageSize = DefaultPageSize
	}
	if p.Page < 1 || p.Page > MaxPage {
		return apierr.ErrBadRequest.WithMessage(InvalidPageMessage())
	}
	if p.PageSize < 1 || p.PageSize > MaxPageSize {
		return apierr.ErrBadRequest.WithMessage(InvalidPageSizeMessage())
	}
	return nil
}

// Offset 校验后的参数对应的偏移，最大 (MaxPage-1)*MaxPageSize，不会溢出 int32。
func (p Params) Offset() int32 {
	return int32((int64(p.Page) - 1) * int64(p.PageSize))
}

// Page 一页数据，带总条数与实际生效的分页参数。没有数据时 Items 输出 []。
type Page[T any] struct {
	Items    []T   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"pageSize"`
}

// New 用已校验的参数构造一页结果。
func New[T any](items []T, total int64, params Params) Page[T] {
	if items == nil {
		items = []T{}
	}
	return Page[T]{Items: items, Total: total, Page: params.Page, PageSize: params.PageSize}
}

// FromJSON 解码数据库聚合出的一页 JSON；normalize 非空时处理解码后的每一项（如把时间还原为 UTC）。
func FromJSON[T any](raw []byte, total int64, params Params, normalize func(*T)) (Page[T], error) {
	var items []T
	if err := json.Unmarshal(raw, &items); err != nil {
		return Page[T]{}, err
	}
	if normalize != nil {
		for i := range items {
			normalize(&items[i])
		}
	}
	return New(items, total, params), nil
}

// Map 逐项转换一页结果，保留总条数与分页参数。
func Map[S, T any](page Page[S], convert func(S) T) Page[T] {
	items := make([]T, len(page.Items))
	for i, item := range page.Items {
		items[i] = convert(item)
	}
	return Page[T]{Items: items, Total: page.Total, Page: page.Page, PageSize: page.PageSize}
}

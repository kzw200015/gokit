package request_test

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kzw200015/gokit/httpx/request"
	"github.com/kzw200015/gokit/testutil"
)

func newMultipartRequest(t *testing.T, write func(*multipart.Writer)) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	write(w)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

// TestReadFiles 流式读取不受 Go 解析表单时 1000 个 part 的限制，文件名保留目录，同时返回其他表单字段。
func TestReadFiles(t *testing.T) {
	t.Parallel()
	const n = 1200
	req := newMultipartRequest(t, func(w *multipart.Writer) {
		if err := w.WriteField("targets", "[]"); err != nil {
			t.Fatal(err)
		}
		for i := range n {
			part, err := w.CreateFormFile("files", fmt.Sprintf("文件夹/%d/%d.xml", i, i))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fmt.Fprint(part, i); err != nil {
				t.Fatal(err)
			}
		}
	})

	files, fields, err := request.ReadFiles(httptest.NewRecorder(), req, request.FileLimits{MaxFiles: n, MaxFileMB: 1, MaxUploadMB: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != n {
		t.Fatalf("读出 %d 份, want %d", len(files), n)
	}
	if f := files[n-1]; f.Name != fmt.Sprintf("文件夹/%d/%d.xml", n-1, n-1) || string(f.Data) != fmt.Sprint(n-1) {
		t.Errorf("最后一份 = %q %v", f.Name, f.Data)
	}
	if got := fields.Get("targets"); got != "[]" {
		t.Errorf("targets = %q, want []", got)
	}
}

func TestReadOptionalFilesAndLimits(t *testing.T) {
	t.Parallel()

	limits := request.FileLimits{MaxFiles: 1, MaxFileMB: 1, MaxUploadMB: 1}

	// 无文件：ReadOptionalFiles 返回空切片与字段，ReadFiles 返回 400
	noFiles := func() *http.Request {
		return newMultipartRequest(t, func(w *multipart.Writer) {
			if err := w.WriteField("form", `{"title":"a"}`); err != nil {
				t.Fatal(err)
			}
		})
	}
	files, fields, err := request.ReadOptionalFiles(httptest.NewRecorder(), noFiles(), limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 || fields.Get("form") != `{"title":"a"}` {
		t.Errorf("ReadOptionalFiles = (%d files, %q), want (0, form)", len(files), fields.Get("form"))
	}
	_, _, err = request.ReadFiles(httptest.NewRecorder(), noFiles(), limits)
	testutil.AssertAppError(t, err, http.StatusBadRequest, "请选择要上传的文件")

	// 合计超过 MaxUploadMB（含 MaxBytesReader 触发）返回 413
	bigPayload := bytes.Repeat([]byte("a"), 1<<20+1)
	overTotal := newMultipartRequest(t, func(w *multipart.Writer) {
		for _, name := range []string{"1.xml", "2.xml"} {
			part, err := w.CreateFormFile("files", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(bigPayload[:600<<10]); err != nil {
				t.Fatal(err)
			}
		}
	})
	_, _, err = request.ReadFiles(httptest.NewRecorder(), overTotal, request.FileLimits{MaxFiles: 2, MaxFileMB: 1, MaxUploadMB: 1})
	testutil.AssertAppError(t, err, http.StatusRequestEntityTooLarge, "一次上传的文件合计不能超过 1 MB")

	// 无 Content-Length 的 chunked 超大请求体触发 *http.MaxBytesError，返回 413
	hugeChunked := newMultipartRequest(t, func(w *multipart.Writer) {
		part, err := w.CreateFormFile("files", "huge.xml")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(bytes.Repeat([]byte("b"), 2<<20+1024)); err != nil {
			t.Fatal(err)
		}
	})
	hugeChunked.ContentLength = -1
	_, _, err = request.ReadFiles(httptest.NewRecorder(), hugeChunked, request.FileLimits{MaxFiles: 2, MaxFileMB: 5, MaxUploadMB: 1})
	testutil.AssertAppError(t, err, http.StatusRequestEntityTooLarge, "一次上传的文件合计不能超过 1 MB")
}

func TestReadFilesCustomFieldName(t *testing.T) {
	t.Parallel()
	req := newMultipartRequest(t, func(w *multipart.Writer) {
		part, err := w.CreateFormFile("attachments", "doc.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
	})
	files, _, err := request.ReadFiles(httptest.NewRecorder(), req, request.FileLimits{
		FieldName:   "attachments",
		MaxFiles:    1,
		MaxFileMB:   1,
		MaxUploadMB: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "doc.txt" || string(files[0].Data) != "hello" {
		t.Fatalf("files = %+v, want [doc.txt:hello]", files)
	}
}

func TestReadFilesValidationAndEdgeCases(t *testing.T) {
	t.Parallel()

	// 份数超限返回 400
	tooMany := newMultipartRequest(t, func(w *multipart.Writer) {
		for _, name := range []string{"a.txt", "b.txt"} {
			part, err := w.CreateFormFile("files", name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = part.Write([]byte("x"))
		}
	})
	_, _, err := request.ReadFiles(httptest.NewRecorder(), tooMany, request.FileLimits{MaxFiles: 1, MaxFileMB: 1, MaxUploadMB: 2})
	testutil.AssertAppError(t, err, http.StatusBadRequest, "一次最多上传 1 份文件")

	// 单份超限返回 400
	singleBig := newMultipartRequest(t, func(w *multipart.Writer) {
		part, err := w.CreateFormFile("files", "big.bin")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(bytes.Repeat([]byte("a"), 1<<20+1))
	})
	_, _, err = request.ReadFiles(httptest.NewRecorder(), singleBig, request.FileLimits{MaxFiles: 2, MaxFileMB: 1, MaxUploadMB: 2})
	testutil.AssertAppError(t, err, http.StatusBadRequest, "「big.bin」超过 1 MB")

	// 海量空值普通表单字段触发字段限额返回 400（防内存放大）
	manyEmptyFields := newMultipartRequest(t, func(w *multipart.Writer) {
		for i := range 20000 {
			if err := w.WriteField(fmt.Sprintf("k%d", i), ""); err != nil {
				t.Fatal(err)
			}
		}
	})
	_, _, err = request.ReadOptionalFiles(httptest.NewRecorder(), manyEmptyFields, request.FileLimits{MaxFiles: 2, MaxFileMB: 1, MaxUploadMB: 10})
	testutil.AssertAppError(t, err, http.StatusBadRequest, "请求里文件以外的字段太大")

	// 跳过非目标文件字段；非 multipart 请求返回 400
	otherField := newMultipartRequest(t, func(w *multipart.Writer) {
		p1, _ := w.CreateFormFile("ignored", "skip.txt")
		_, _ = p1.Write([]byte("skip"))
		p2, _ := w.CreateFormFile("files", "keep.txt")
		_, _ = p2.Write([]byte("keep"))
	})
	files, _, err := request.ReadFiles(httptest.NewRecorder(), otherField, request.FileLimits{MaxFiles: 2, MaxFileMB: 1, MaxUploadMB: 1})
	if err != nil || len(files) != 1 || files[0].Name != "keep.txt" {
		t.Fatalf("files = (%+v, %v), want [keep.txt]", files, err)
	}

	plainReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", bytes.NewReader([]byte("plain")))
	_, _, err = request.ReadFiles(httptest.NewRecorder(), plainReq, request.FileLimits{MaxFiles: 1, MaxFileMB: 1, MaxUploadMB: 1})
	testutil.AssertAppError(t, err, http.StatusBadRequest, "请求参数错误")
}

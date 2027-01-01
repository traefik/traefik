package httputil

import (
	"errors"
	"io"
	"net/http"
)

type requestBody struct {
	io.ReadCloser

	remaining int64
}

func newRequestBody(req *http.Request) io.ReadCloser {
	if req.Body == nil || req.ContentLength <= 0 {
		return req.Body
	}

	return &requestBody{ReadCloser: req.Body, remaining: req.ContentLength}
}

func (b *requestBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)

	if b.remaining <= 0 && errors.Is(err, http.ErrBodyReadAfterClose) {
		return n, io.EOF
	}

	return n, err
}

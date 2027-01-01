package httputil

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
)

func TestRequestBody_ReadAfterClose(t *testing.T) {
	testCases := []struct {
		desc     string
		read     int
		expected error
	}{
		{
			desc:     "body fully read before it is closed",
			read:     6,
			expected: io.EOF,
		},
		{
			desc:     "body partially read before it is closed",
			read:     3,
			expected: http.ErrBodyReadAfterClose,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			req, err := http.ReadRequest(bufio.NewReader(strings.NewReader("POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 6\r\n\r\nfoobar")))
			require.NoError(t, err)

			body := newRequestBody(req)

			_, err = io.ReadFull(body, make([]byte, test.read))
			require.NoError(t, err)
			require.NoError(t, body.Close())

			_, err = body.Read(make([]byte, 1))
			assert.Equal(t, test.expected, err)
		})
	}
}

func TestResponseNotTruncatedByClosedRequestBody(t *testing.T) {
	finish := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		_, err := io.ReadAll(req.Body)
		assert.NoError(t, err)

		_, _ = rw.Write([]byte("foo"))
		_ = http.NewResponseController(rw).Flush()

		select {
		case <-finish:
		case <-req.Context().Done():
		}

		_, _ = rw.Write([]byte("bar"))
	}))
	t.Cleanup(backend.Close)

	transportManager := &transportManagerMock{
		roundTrippers: map[string]http.RoundTripper{"default": &http.Transport{}},
	}

	proxy, err := NewProxyBuilder(transportManager, nil).Build("default", testhelpers.MustParseURL(backend.URL), true, false, -1)
	require.NoError(t, err)

	responseStarted := make(chan struct{})
	requestWritten := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) { requestWritten <- info.Err },
		})

		outReq := req.WithContext(ctx)
		outReq.Body = &delayedEOFBody{ReadCloser: req.Body, remaining: req.ContentLength, release: responseStarted}

		proxy.ServeHTTP(rw, outReq)
	}))
	t.Cleanup(server.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL, strings.NewReader("request"))
	require.NoError(t, err)

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = res.Body.Close() })

	close(responseStarted)
	assert.NoError(t, <-requestWritten)
	close(finish)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.Equal(t, "foobar", string(body))
}

type delayedEOFBody struct {
	io.ReadCloser

	remaining int64
	release   <-chan struct{}
}

func (b *delayedEOFBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		<-b.release
	}

	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)

	return n, err
}

package consulcatalog

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/consul/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetConsulServicesDataTimeout(t *testing.T) {
	testCases := []struct {
		desc    string
		path    string
		connect bool
	}{
		{desc: "catalog", path: "/v1/catalog/services"},
		{desc: "health", path: "/v1/health/service/web"},
		{desc: "connect", path: "/v1/health/connect/web", connect: true},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				transport := &consulTransport{stuckPath: test.path}
				p := newTestProvider(t, transport)
				p.ConnectAware = test.connect
				p.ConnectByDefault = test.connect

				start := time.Now()
				_, err := p.getConsulServicesData(t.Context())
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, 30*time.Second, time.Since(start))

				transport.stuckPath = ""
				transport.delay = 20 * time.Second
				start = time.Now()
				data, err := p.getConsulServicesData(t.Context())
				require.NoError(t, err)
				require.Len(t, data, 1)
				assert.Equal(t, "web", data[0].Name)
				assert.Equal(t, 40*time.Second, time.Since(start))
			})
		})
	}
}

func TestGetConsulServicesDataCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newTestProvider(t, &consulTransport{stuckPath: "/v1/health/service/web"})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		start := time.Now()
		time.AfterFunc(time.Second, cancel)
		_, err := p.getConsulServicesData(ctx)
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, time.Second, time.Since(start))
	})
}

func newTestProvider(t *testing.T, transport http.RoundTripper) *Provider {
	t.Helper()

	client, err := api.NewClient(&api.Config{HttpClient: &http.Client{Transport: transport}})
	require.NoError(t, err)

	p := &Provider{client: client}
	p.SetDefaults()

	return p
}

type consulTransport struct {
	stuckPath string
	delay     time.Duration
}

func (c *consulTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == c.stuckPath {
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(time.Minute):
			return nil, errors.New("Consul request did not time out")
		}
	}

	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case <-time.After(c.delay):
	}

	body := `[{"Node":{},"Service":{"Service":"web"}}]`
	if req.URL.Path == "/v1/catalog/services" {
		body = `{"web":[]}`
	}

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

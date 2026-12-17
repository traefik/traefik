package ingressnginx_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares/respondingtimeout"
	ingressnginx "github.com/traefik/traefik/v3/pkg/provider/kubernetes/ingress-nginx"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestIngressNGINXRouterReadTimeoutSlowBody(t *testing.T) {
	conf := buildIngressNGINXConfiguration(t,
		"services.yml",
		"ingressclasses.yml",
		"ingresses/ingress-with-proxy-read-timeout.yml",
	)

	router, ok := conf.HTTP.Routers["default-7-ingress-with-proxy-timeout-26-rule-0-path-0"]
	require.True(t, ok)

	var timeouts dynamic.RouterRespondingTimeouts
	if router.RespondingTimeouts != nil {
		timeouts = *router.RespondingTimeouts
	}

	handler, err := respondingtimeout.WrapHandler(timeouts)(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if _, err := io.Copy(io.Discard, req.Body); err != nil {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		rw.WriteHeader(http.StatusOK)
	}))
	require.NoError(t, err)

	server := httptest.NewUnstartedServer(handler)
	// Bounds reading the whole request, like an entrypoint without a router override.
	server.Config.ReadTimeout = 200 * time.Millisecond
	server.Start()
	t.Cleanup(server.Close)

	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })

	req, err := http.NewRequest(http.MethodPost, server.URL, reader)
	require.NoError(t, err)

	// Stream the body for longer than the server read timeout, without long idle gaps.
	go func() {
		chunk := bytes.Repeat([]byte("a"), 1024)
		for range 20 {
			if _, err := writer.Write(chunk); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = writer.Close()
	}()

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func buildIngressNGINXConfiguration(t *testing.T, paths ...string) *dynamic.Configuration {
	t.Helper()

	var k8sObjects []runtime.Object
	for _, path := range paths {
		content, err := os.ReadFile(filepath.Join("fixtures", filepath.FromSlash(path)))
		require.NoError(t, err)

		k8sObjects = append(k8sObjects, k8s.MustParseYaml(content)...)
	}

	client := ingressnginx.NewClient(kubefake.NewClientset(k8sObjects...))

	eventCh, err := client.WatchAll(t.Context(), "", "")
	require.NoError(t, err)
	if len(k8sObjects) > 0 {
		<-eventCh
	}

	p := ingressnginx.Provider{
		NonTLSEntryPoints: []string{"http"},
		TLSEntryPoints:    []string{"https"},
	}
	p.SetDefaults()
	require.NoError(t, p.InitWithClient(client))

	return p.BuildConfiguration(t.Context())
}

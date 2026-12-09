package healthcheck

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const delta float64 = 1e-10

func TestNewServiceHealthChecker_durations(t *testing.T) {
	testCases := []struct {
		desc        string
		config      *dynamic.ServerHealthCheck
		expInterval time.Duration
		expTimeout  time.Duration
		expFails    int
		expPasses   int
	}{
		{
			desc:        "default values",
			config:      &dynamic.ServerHealthCheck{},
			expInterval: time.Duration(dynamic.DefaultHealthCheckInterval),
			expTimeout:  time.Duration(dynamic.DefaultHealthCheckTimeout),
			expFails:    1,
			expPasses:   1,
		},
		{
			desc: "out of range values",
			config: &dynamic.ServerHealthCheck{
				Interval: ptypes.Duration(-time.Second),
				Timeout:  ptypes.Duration(-time.Second),
				Fails:    -1,
				Passes:   -1,
			},
			expInterval: time.Duration(dynamic.DefaultHealthCheckInterval),
			expTimeout:  time.Duration(dynamic.DefaultHealthCheckTimeout),
			expFails:    1,
			expPasses:   1,
		},
		{
			desc: "custom durations",
			config: &dynamic.ServerHealthCheck{
				Interval: ptypes.Duration(time.Second * 10),
				Timeout:  ptypes.Duration(time.Second * 5),
				Fails:    2,
				Passes:   3,
			},
			expInterval: time.Second * 10,
			expTimeout:  time.Second * 5,
			expFails:    2,
			expPasses:   3,
		},
		{
			desc: "interval shorter than timeout",
			config: &dynamic.ServerHealthCheck{
				Interval: ptypes.Duration(time.Second),
				Timeout:  ptypes.Duration(time.Second * 5),
			},
			expInterval: time.Second,
			expTimeout:  time.Second * 5,
			expFails:    1,
			expPasses:   1,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			healthChecker := NewServiceHealthChecker(t.Context(), nil, test.config, nil, nil, http.DefaultTransport, nil, "")
			assert.Equal(t, test.expInterval, healthChecker.interval)
			assert.Equal(t, test.expTimeout, healthChecker.timeout)
			assert.Equal(t, test.expFails, healthChecker.fails)
			assert.Equal(t, test.expPasses, healthChecker.passes)
		})
	}
}

func TestServiceHealthChecker_newRequest(t *testing.T) {
	testCases := []struct {
		desc        string
		targetURL   string
		config      dynamic.ServerHealthCheck
		expTarget   string
		expError    bool
		expHostname string
		expHeader   string
		expMethod   string
	}{
		{
			desc:      "no port override",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Path: "/test",
				Port: 0,
			},
			expError:    false,
			expTarget:   "http://backend1:80/test",
			expHostname: "backend1:80",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "port override",
			targetURL: "http://backend2:80",
			config: dynamic.ServerHealthCheck{
				Path: "/test",
				Port: 8080,
			},
			expError:    false,
			expTarget:   "http://backend2:8080/test",
			expHostname: "backend2:8080",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "no port override with no port in server URL",
			targetURL: "http://backend1",
			config: dynamic.ServerHealthCheck{
				Path: "/health",
				Port: 0,
			},
			expError:    false,
			expTarget:   "http://backend1/health",
			expHostname: "backend1",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "port override with no port in server URL",
			targetURL: "http://backend2",
			config: dynamic.ServerHealthCheck{
				Path: "/health",
				Port: 8080,
			},
			expError:    false,
			expTarget:   "http://backend2:8080/health",
			expHostname: "backend2:8080",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "scheme override",
			targetURL: "https://backend1:80",
			config: dynamic.ServerHealthCheck{
				Scheme: "http",
				Path:   "/test",
				Port:   0,
			},
			expError:    false,
			expTarget:   "http://backend1:80/test",
			expHostname: "backend1:80",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "path is an ablsolute URL",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Path: "http://backend2/health?powpow=do",
			},
			expError: true,
		},
		{
			desc:      "path with param",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Path: "/health?powpow=do",
				Port: 0,
			},
			expError:    false,
			expTarget:   "http://backend1:80/health?powpow=do",
			expHostname: "backend1:80",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "path with params",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Path: "/health?powpow=do&do=powpow",
				Port: 0,
			},
			expError:    false,
			expTarget:   "http://backend1:80/health?powpow=do&do=powpow",
			expHostname: "backend1:80",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "path with invalid path",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Path: ":",
				Port: 0,
			},
			expError:    true,
			expTarget:   "",
			expHostname: "backend1:80",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "override hostname",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Hostname: "myhost",
				Path:     "/",
			},
			expTarget:   "http://backend1:80/",
			expHostname: "myhost",
			expHeader:   "",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "not override hostname",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Hostname: "",
				Path:     "/",
			},
			expTarget:   "http://backend1:80/",
			expHostname: "backend1:80",
			expHeader:   "",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "custom header",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Headers:  map[string]string{"Custom-Header": "foo"},
				Hostname: "",
				Path:     "/",
			},
			expTarget:   "http://backend1:80/",
			expHostname: "backend1:80",
			expHeader:   "foo",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "custom header with hostname override",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Headers:  map[string]string{"Custom-Header": "foo"},
				Hostname: "myhost",
				Path:     "/",
			},
			expTarget:   "http://backend1:80/",
			expHostname: "myhost",
			expHeader:   "foo",
			expMethod:   http.MethodGet,
		},
		{
			desc:      "custom method",
			targetURL: "http://backend1:80",
			config: dynamic.ServerHealthCheck{
				Path:   "/",
				Method: http.MethodHead,
			},
			expTarget:   "http://backend1:80/",
			expHostname: "backend1:80",
			expMethod:   http.MethodHead,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			shc := ServiceHealthChecker{config: &test.config}

			u := testhelpers.MustParseURL(test.targetURL)
			req, err := shc.newRequest(t.Context(), u)

			if test.expError {
				require.Error(t, err)
				assert.Nil(t, req)
			} else {
				require.NoError(t, err, "failed to create new request")
				require.NotNil(t, req)

				assert.Equal(t, test.expTarget, req.URL.String())
				assert.Equal(t, test.expHeader, req.Header.Get("Custom-Header"))
				assert.Equal(t, test.expHostname, req.Host)
				assert.Equal(t, test.expMethod, req.Method)
			}
		})
	}
}

func TestServiceHealthChecker_checkHealthHTTP_NotFollowingRedirects(t *testing.T) {
	redirectServerCalled := false
	redirectTestServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		redirectServerCalled = true
	}))
	defer redirectTestServer.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(dynamic.DefaultHealthCheckTimeout))
	defer cancel()

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.Header().Add("location", redirectTestServer.URL)
		rw.WriteHeader(http.StatusSeeOther)
	}))
	defer server.Close()

	config := &dynamic.ServerHealthCheck{
		Path:            "/path",
		FollowRedirects: new(false),
		Interval:        dynamic.DefaultHealthCheckInterval,
		Timeout:         dynamic.DefaultHealthCheckTimeout,
	}
	healthChecker := NewServiceHealthChecker(ctx, nil, config, nil, nil, http.DefaultTransport, nil, "")

	err := healthChecker.checkHealthHTTP(ctx, testhelpers.MustParseURL(server.URL))
	require.NoError(t, err)

	assert.False(t, redirectServerCalled, "HTTP redirect must not be followed")
}

func TestServiceHealthChecker_Launch(t *testing.T) {
	testCases := []struct {
		desc                  string
		mode                  string
		status                int
		server                StartTestServer
		expNumRemovedServers  int
		expNumUpsertedServers int
		expGaugeValue         float64
		targetStatus          string
	}{
		{
			desc:                  "healthy server staying healthy",
			server:                newHTTPServer(http.StatusOK),
			expNumRemovedServers:  0,
			expNumUpsertedServers: 1,
			expGaugeValue:         1,
			targetStatus:          runtime.StatusUp,
		},
		{
			desc:                  "healthy server staying healthy, with custom code status check",
			server:                newHTTPServer(http.StatusNotFound),
			status:                http.StatusNotFound,
			expNumRemovedServers:  0,
			expNumUpsertedServers: 1,
			expGaugeValue:         1,
			targetStatus:          runtime.StatusUp,
		},
		{
			desc:                  "healthy server staying healthy (StatusNoContent)",
			server:                newHTTPServer(http.StatusNoContent),
			expNumRemovedServers:  0,
			expNumUpsertedServers: 1,
			expGaugeValue:         1,
			targetStatus:          runtime.StatusUp,
		},
		{
			desc:                  "healthy server staying healthy (StatusPermanentRedirect)",
			server:                newHTTPServer(http.StatusPermanentRedirect),
			expNumRemovedServers:  0,
			expNumUpsertedServers: 1,
			expGaugeValue:         1,
			targetStatus:          runtime.StatusUp,
		},
		{
			desc:                  "healthy server becoming sick",
			server:                newHTTPServer(http.StatusServiceUnavailable),
			expNumRemovedServers:  1,
			expNumUpsertedServers: 0,
			expGaugeValue:         0,
			targetStatus:          runtime.StatusDown,
		},
		{
			desc:                  "healthy server becoming sick, with custom code status check",
			server:                newHTTPServer(http.StatusOK),
			status:                http.StatusServiceUnavailable,
			expNumRemovedServers:  1,
			expNumUpsertedServers: 0,
			expGaugeValue:         0,
			targetStatus:          runtime.StatusDown,
		},
		{
			desc:                  "healthy server toggling to sick and back to healthy",
			server:                newHTTPServer(http.StatusServiceUnavailable, http.StatusOK),
			expNumRemovedServers:  1,
			expNumUpsertedServers: 1,
			expGaugeValue:         1,
			targetStatus:          runtime.StatusUp,
		},
		{
			desc:                  "healthy server toggling to healthy and go to sick",
			server:                newHTTPServer(http.StatusOK, http.StatusServiceUnavailable),
			expNumRemovedServers:  1,
			expNumUpsertedServers: 1,
			expGaugeValue:         0,
			targetStatus:          runtime.StatusDown,
		},
		{
			desc:                  "healthy grpc server staying healthy",
			mode:                  "grpc",
			server:                newGRPCServer(healthpb.HealthCheckResponse_SERVING),
			expNumRemovedServers:  0,
			expNumUpsertedServers: 1,
			expGaugeValue:         1,
			targetStatus:          runtime.StatusUp,
		},
		{
			desc:                  "healthy grpc server becoming sick",
			mode:                  "grpc",
			server:                newGRPCServer(healthpb.HealthCheckResponse_NOT_SERVING),
			expNumRemovedServers:  1,
			expNumUpsertedServers: 0,
			expGaugeValue:         0,
			targetStatus:          runtime.StatusDown,
		},
		{
			desc:                  "healthy grpc server toggling to sick and back to healthy",
			mode:                  "grpc",
			server:                newGRPCServer(healthpb.HealthCheckResponse_NOT_SERVING, healthpb.HealthCheckResponse_SERVING),
			expNumRemovedServers:  1,
			expNumUpsertedServers: 1,
			expGaugeValue:         1,
			targetStatus:          runtime.StatusUp,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			// The context is passed to the health check and
			// canonically canceled by the test server once all expected requests have been received.
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			targetURL, timeout := test.server.Start(t, cancel)

			// Create load balancer with event channel for synchronization.
			expectedEvents := test.expNumRemovedServers + test.expNumUpsertedServers
			lb := &testLoadBalancer{
				RWMutex: &sync.RWMutex{},
				eventCh: make(chan struct{}, expectedEvents+5),
			}

			config := &dynamic.ServerHealthCheck{}
			config.SetDefaults()
			config.Mode = test.mode
			config.Status = test.status
			config.Path = "/path"
			config.Interval = ptypes.Duration(500 * time.Millisecond)
			config.UnhealthyInterval = new(ptypes.Duration(500 * time.Millisecond))
			config.Timeout = ptypes.Duration(499 * time.Millisecond)

			gauge := &testhelpers.CollectingGauge{}
			serviceInfo := &runtime.ServiceInfo{}
			hc := NewServiceHealthChecker(ctx, &MetricsMock{gauge}, config, lb, serviceInfo, http.DefaultTransport, map[string]*url.URL{"test": targetURL}, "foobar")

			wg := sync.WaitGroup{}
			wg.Go(func() {
				hc.Launch(ctx)
			})

			// Wait for expected health check events using channel synchronization.
			for i := range expectedEvents {
				select {
				case <-lb.eventCh:
					// Event received.
					// On the last event, cancel to prevent extra health checks.
					if i == expectedEvents-1 {
						cancel()
					}
				case <-time.After(timeout):
					t.Fatalf("timeout waiting for health check event %d/%d", i+1, expectedEvents)
				}
			}

			// Wait for the health checker goroutine to exit before making assertions.
			wg.Wait()

			lb.RLock()
			removedServers := lb.numRemovedServers
			upsertedServers := lb.numUpsertedServers
			lb.RUnlock()

			assert.Equal(t, test.expNumRemovedServers, removedServers, "removed servers")
			assert.Equal(t, test.expNumUpsertedServers, upsertedServers, "upserted servers")
			assert.InDelta(t, test.expGaugeValue, gauge.GaugeValue, delta, "ServerUp Gauge")
			assert.Equal(t, []string{"service", "foobar", "url", targetURL.String()}, gauge.LastLabelValues)
			assert.Equal(t, map[string]string{targetURL.String(): test.targetStatus}, serviceInfo.GetAllStatus())
		})
	}
}

func TestServiceHealthChecker_handleHealthCheckResultThresholds(t *testing.T) {
	t.Parallel()

	targetURL := testhelpers.MustParseURL("http://127.0.0.1:8080")
	healthTarget := target{targetURL: targetURL, name: "test"}

	lb := &testLoadBalancer{RWMutex: &sync.RWMutex{}}
	gauge := &testhelpers.CollectingGauge{}
	serviceInfo := &runtime.ServiceInfo{}

	hc := &ServiceHealthChecker{
		balancer:    lb,
		info:        serviceInfo,
		metrics:     &MetricsMock{gauge},
		serviceName: "foobar",
		fails:       2,
		passes:      2,
		targets: map[string]*targetState{
			"test": {
				target: healthTarget,
				status: healthStatus{up: true},
			},
		},
	}

	result, ignored := hc.handleHealthCheckResult(t.Context(), healthTarget, 0, false)
	assert.False(t, ignored)
	assert.Equal(t, healthStatusResult{count: 1, threshold: 2}, result)
	assert.Equal(t, 0, lb.numRemovedServers)
	assert.Equal(t, 0, lb.numUpsertedServers)
	assert.Empty(t, serviceInfo.GetAllStatus())

	result, ignored = hc.handleHealthCheckResult(t.Context(), healthTarget, 0, false)
	assert.False(t, ignored)
	assert.Equal(t, healthStatusResult{update: true, count: 2, threshold: 2}, result)
	assert.Equal(t, 1, lb.numRemovedServers)
	assert.Equal(t, 0, lb.numUpsertedServers)
	assert.InDelta(t, float64(0), gauge.GaugeValue, delta)
	assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusDown}, serviceInfo.GetAllStatus())

	result, ignored = hc.handleHealthCheckResult(t.Context(), healthTarget, 0, true)
	assert.False(t, ignored)
	assert.Equal(t, healthStatusResult{count: 1, threshold: 2}, result)
	assert.Equal(t, 1, lb.numRemovedServers)
	assert.Equal(t, 0, lb.numUpsertedServers)
	assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusDown}, serviceInfo.GetAllStatus())

	result, ignored = hc.handleHealthCheckResult(t.Context(), healthTarget, 0, true)
	assert.False(t, ignored)
	assert.Equal(t, healthStatusResult{update: true, count: 2, threshold: 2}, result)
	assert.Equal(t, 1, lb.numRemovedServers)
	assert.Equal(t, 1, lb.numUpsertedServers)
	assert.InDelta(t, float64(1), gauge.GaugeValue, delta)
	assert.Equal(t, []string{"service", "foobar", "url", targetURL.String()}, gauge.LastLabelValues)
	assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusUp}, serviceInfo.GetAllStatus())
}

func TestNewServiceHealthChecker_thresholdLogging(t *testing.T) {
	t.Parallel()

	t.Run("zero values default quietly without error logs", func(t *testing.T) {
		t.Parallel()

		var logBuf bytes.Buffer
		ctx := zerolog.New(&logBuf).WithContext(t.Context())

		hc := NewServiceHealthChecker(ctx, nil, &dynamic.ServerHealthCheck{
			Interval: dynamic.DefaultHealthCheckInterval,
			Timeout:  dynamic.DefaultHealthCheckTimeout,
		}, nil, nil, http.DefaultTransport, nil, "svc")

		assert.Equal(t, 1, hc.fails)
		assert.Equal(t, 1, hc.passes)
		assert.Empty(t, logBuf.String())
	})

	t.Run("negative values log errors and fall back to one", func(t *testing.T) {
		t.Parallel()

		var logBuf bytes.Buffer
		ctx := zerolog.New(&logBuf).WithContext(t.Context())

		hc := NewServiceHealthChecker(ctx, nil, &dynamic.ServerHealthCheck{
			Interval: dynamic.DefaultHealthCheckInterval,
			Timeout:  dynamic.DefaultHealthCheckTimeout,
			Fails:    -1,
			Passes:   -2,
		}, nil, nil, http.DefaultTransport, nil, "svc")

		assert.Equal(t, 1, hc.fails)
		assert.Equal(t, 1, hc.passes)
		assert.Contains(t, logBuf.String(), "Health check fails smaller than one")
		assert.Contains(t, logBuf.String(), "Health check passes smaller than one")
	})
}

func TestPassiveAndActiveHealthCheck(t *testing.T) {
	t.Parallel()

	t.Run("passive removal requires consecutive active passes and failure resets count", func(t *testing.T) {
		t.Parallel()

		targetURL := testhelpers.MustParseURL("http://127.0.0.1:8080")
		lb := &testLoadBalancer{RWMutex: &sync.RWMutex{}}
		gauge := &testhelpers.CollectingGauge{}
		serviceInfo := &runtime.ServiceInfo{}
		serviceInfo.UpdateServerStatus(targetURL.String(), runtime.StatusUp)

		active := NewServiceHealthChecker(
			t.Context(),
			&MetricsMock{gauge},
			&dynamic.ServerHealthCheck{
				Path:     "/health",
				Interval: ptypes.Duration(time.Second),
				Timeout:  ptypes.Duration(time.Second),
				Fails:    2,
				Passes:   3,
			},
			lb,
			serviceInfo,
			http.DefaultTransport,
			map[string]*url.URL{targetURL.String(): targetURL},
			"foobar",
		)
		passive := NewPassiveHealthChecker("foobar", lb, 1, ptypes.Duration(50*time.Millisecond), active, &MetricsMock{gauge})

		failingHandler := passive.WrapHandler(t.Context(), http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(http.StatusInternalServerError)
		}), targetURL.String())

		failingHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

		assert.Equal(t, 1, lb.numRemovedServers)
		assert.Equal(t, 0, lb.numUpsertedServers)
		assert.InDelta(t, float64(0), gauge.GaugeValue, delta)
		assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusDown}, serviceInfo.GetAllStatus())

		runActiveProbe := func(up bool) (healthStatusResult, bool) {
			t.Helper()
			tgt, gen, ok := active.startCheck(targetURL.String(), false)
			require.True(t, ok)
			return active.handleHealthCheckResult(t.Context(), tgt, gen, up)
		}

		res, ignored := runActiveProbe(true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{count: 1, threshold: 3}, res)
		assert.Equal(t, 0, lb.numUpsertedServers)

		res, ignored = runActiveProbe(true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{count: 2, threshold: 3}, res)
		assert.Equal(t, 0, lb.numUpsertedServers)

		// A failure resets the consecutive pass counter.
		res, ignored = runActiveProbe(false)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{update: true}, res)
		assert.Equal(t, 0, lb.numUpsertedServers)
		assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusDown}, serviceInfo.GetAllStatus())

		res, ignored = runActiveProbe(true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{count: 1, threshold: 3}, res)
		assert.Equal(t, 0, lb.numUpsertedServers)

		res, ignored = runActiveProbe(true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{count: 2, threshold: 3}, res)
		assert.Equal(t, 0, lb.numUpsertedServers)

		res, ignored = runActiveProbe(true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{update: true, count: 3, threshold: 3}, res)
		assert.Equal(t, 1, lb.numUpsertedServers)
		assert.InDelta(t, float64(1), gauge.GaugeValue, delta)
		assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusUp}, serviceInfo.GetAllStatus())
	})

	t.Run("default passes=1 restores on first active success after passive removal", func(t *testing.T) {
		t.Parallel()

		targetURL := testhelpers.MustParseURL("http://127.0.0.1:8080")
		lb := &testLoadBalancer{RWMutex: &sync.RWMutex{}}
		gauge := &testhelpers.CollectingGauge{}
		serviceInfo := &runtime.ServiceInfo{}

		active := NewServiceHealthChecker(
			t.Context(),
			&MetricsMock{gauge},
			&dynamic.ServerHealthCheck{
				Path:     "/health",
				Interval: ptypes.Duration(time.Second),
				Timeout:  ptypes.Duration(time.Second),
			},
			lb,
			serviceInfo,
			http.DefaultTransport,
			map[string]*url.URL{targetURL.String(): targetURL},
			"foobar",
		)
		passive := NewPassiveHealthChecker("foobar", lb, 1, ptypes.Duration(50*time.Millisecond), active, &MetricsMock{gauge})

		failingHandler := passive.WrapHandler(t.Context(), http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(http.StatusInternalServerError)
		}), targetURL.String())

		failingHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		assert.Equal(t, 1, lb.numRemovedServers)
		assert.Equal(t, 0, lb.numUpsertedServers)

		tgt, gen, ok := active.startCheck(targetURL.String(), false)
		require.True(t, ok)

		res, ignored := active.handleHealthCheckResult(t.Context(), tgt, gen, true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{update: true, count: 1, threshold: 1}, res)
		assert.Equal(t, 1, lb.numUpsertedServers)
		assert.InDelta(t, float64(1), gauge.GaugeValue, delta)
		assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusUp}, serviceInfo.GetAllStatus())
	})

	t.Run("passive-only restores after failure window without active health check", func(t *testing.T) {
		t.Parallel()

		targetURL := "http://127.0.0.1:8080"
		lb := &testLoadBalancer{
			RWMutex: &sync.RWMutex{},
			eventCh: make(chan struct{}, 4),
		}
		gauge := &syncGauge{}
		passive := NewPassiveHealthChecker("foobar", lb, 1, ptypes.Duration(30*time.Millisecond), nil, &MetricsMock{gauge})

		failingHandler := passive.WrapHandler(t.Context(), http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(http.StatusInternalServerError)
		}), targetURL)

		failingHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

		select {
		case <-lb.eventCh:
		case <-time.After(time.Second):
			t.Fatal("timeout waiting for passive removal")
		}

		select {
		case <-lb.eventCh:
		case <-time.After(time.Second):
			t.Fatal("timeout waiting for passive recovery")
		}

		lb.RLock()
		removed := lb.numRemovedServers
		upserted := lb.numUpsertedServers
		lb.RUnlock()

		assert.Equal(t, 1, removed)
		assert.Equal(t, 1, upserted)
		require.Eventually(t, func() bool {
			return gauge.Value() == 1
		}, time.Second, 5*time.Millisecond)
	})

	t.Run("stale in-flight active probe does not restore backend removed by passive check", func(t *testing.T) {
		t.Parallel()

		targetURL := testhelpers.MustParseURL("http://127.0.0.1:8080")
		lb := &testLoadBalancer{RWMutex: &sync.RWMutex{}}
		gauge := &testhelpers.CollectingGauge{}
		serviceInfo := &runtime.ServiceInfo{}

		active := NewServiceHealthChecker(
			t.Context(),
			&MetricsMock{gauge},
			&dynamic.ServerHealthCheck{
				Path:     "/health",
				Interval: ptypes.Duration(time.Second),
				Timeout:  ptypes.Duration(time.Second),
				Passes:   2,
			},
			lb,
			serviceInfo,
			http.DefaultTransport,
			map[string]*url.URL{targetURL.String(): targetURL},
			"foobar",
		)
		passive := NewPassiveHealthChecker("foobar", lb, 1, ptypes.Duration(50*time.Millisecond), active, &MetricsMock{gauge})

		// Start an active probe while the target is still healthy.
		staleTarget, staleGen, ok := active.startCheck(targetURL.String(), true)
		require.True(t, ok)

		// Passive health check removes the target while the active probe is in flight.
		failingHandler := passive.WrapHandler(t.Context(), http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(http.StatusInternalServerError)
		}), targetURL.String())
		failingHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

		assert.Equal(t, 1, lb.numRemovedServers)
		assert.Equal(t, 0, lb.numUpsertedServers)
		assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusDown}, serviceInfo.GetAllStatus())

		// The stale probe completes successfully, but must be ignored.
		_, ignored := active.handleHealthCheckResult(t.Context(), staleTarget, staleGen, true)
		assert.True(t, ignored)
		assert.Equal(t, 0, lb.numUpsertedServers)
		assert.InDelta(t, float64(0), gauge.GaugeValue, delta)
		assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusDown}, serviceInfo.GetAllStatus())

		// Fresh probes after passive removal still need full passes=2 consecutive successes.
		tgt, gen, ok := active.startCheck(targetURL.String(), false)
		require.True(t, ok)
		res, ignored := active.handleHealthCheckResult(t.Context(), tgt, gen, true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{count: 1, threshold: 2}, res)
		assert.Equal(t, 0, lb.numUpsertedServers)

		tgt, gen, ok = active.startCheck(targetURL.String(), false)
		require.True(t, ok)
		res, ignored = active.handleHealthCheckResult(t.Context(), tgt, gen, true)
		assert.False(t, ignored)
		assert.Equal(t, healthStatusResult{update: true, count: 2, threshold: 2}, res)
		assert.Equal(t, 1, lb.numUpsertedServers)
		assert.InDelta(t, float64(1), gauge.GaugeValue, delta)
		assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusUp}, serviceInfo.GetAllStatus())
	})
}

func TestPassiveAndActiveHealthCheck_concurrent(t *testing.T) {
	t.Parallel()

	var healthy atomic.Bool
	healthy.Store(true)

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if healthy.Load() {
			rw.WriteHeader(http.StatusOK)
			return
		}
		rw.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	targetURL := testhelpers.MustParseURL(server.URL)
	lb := &testLoadBalancer{RWMutex: &sync.RWMutex{}}
	gauge := &testhelpers.CollectingGauge{}
	serviceInfo := &runtime.ServiceInfo{}
	serviceInfo.UpdateServerStatus(targetURL.String(), runtime.StatusUp)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	active := NewServiceHealthChecker(
		ctx,
		&MetricsMock{gauge},
		&dynamic.ServerHealthCheck{
			Path:              "/health",
			Interval:          ptypes.Duration(10 * time.Millisecond),
			UnhealthyInterval: new(ptypes.Duration(10 * time.Millisecond)),
			Timeout:           ptypes.Duration(200 * time.Millisecond),
			Fails:             2,
			Passes:            3,
		},
		lb,
		serviceInfo,
		http.DefaultTransport,
		map[string]*url.URL{targetURL.String(): targetURL},
		"foobar",
	)
	passive := NewPassiveHealthChecker("foobar", lb, 1, ptypes.Duration(50*time.Millisecond), active, &MetricsMock{gauge})

	failingHandler := passive.WrapHandler(ctx, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusInternalServerError)
	}), targetURL.String())

	var activeWG sync.WaitGroup
	activeWG.Go(func() {
		active.Launch(ctx)
	})

	// Concurrently drive passive removals while active health checks run.
	var passiveWG sync.WaitGroup
	for range 4 {
		passiveWG.Go(func() {
			for range 10 {
				failingHandler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	passiveWG.Wait()

	// Once passive failures stop and the backend stays healthy, active probes must converge status to UP.
	require.Eventually(t, func() bool {
		return serviceInfo.GetAllStatus()[targetURL.String()] == runtime.StatusUp
	}, 2*time.Second, 10*time.Millisecond)

	cancel()
	activeWG.Wait()

	lb.RLock()
	removed := lb.numRemovedServers
	upserted := lb.numUpsertedServers
	lb.RUnlock()

	assert.Positive(t, removed)
	assert.Positive(t, upserted)
	assert.InDelta(t, float64(1), gauge.GaugeValue, delta)
	assert.Equal(t, map[string]string{targetURL.String(): runtime.StatusUp}, serviceInfo.GetAllStatus())
}

func TestDifferentIntervals(t *testing.T) {
	// The context is passed to the health check and
	// canonically canceled by the test server once all expected requests have been received.
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	healthyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	healthyURL := testhelpers.MustParseURL(healthyServer.URL)

	unhealthyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	unhealthyURL := testhelpers.MustParseURL(unhealthyServer.URL)

	lb := &testLoadBalancer{RWMutex: &sync.RWMutex{}}

	config := &dynamic.ServerHealthCheck{
		Mode:              "http",
		Path:              "/path",
		Interval:          ptypes.Duration(500 * time.Millisecond),
		UnhealthyInterval: new(ptypes.Duration(50 * time.Millisecond)),
		Timeout:           ptypes.Duration(499 * time.Millisecond),
	}

	gauge := &testhelpers.CollectingGauge{}
	serviceInfo := &runtime.ServiceInfo{}
	hc := NewServiceHealthChecker(ctx, &MetricsMock{gauge}, config, lb, serviceInfo, http.DefaultTransport, map[string]*url.URL{"healthy": healthyURL, "unhealthy": unhealthyURL}, "foobar")

	wg := sync.WaitGroup{}
	wg.Go(func() {
		hc.Launch(ctx)
	})

	select {
	case <-time.After(2 * time.Second):
		break
	case <-ctx.Done():
		wg.Wait()
	}

	lb.Lock()
	defer lb.Unlock()

	assert.Greater(t, lb.numRemovedServers, lb.numUpsertedServers, "removed servers greater than upserted servers")
}

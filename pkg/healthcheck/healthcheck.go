package healthcheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"sync"
	"time"

	gokitmetrics "github.com/go-kit/kit/metrics"
	"github.com/rs/zerolog/log"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"golang.org/x/sync/singleflight"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

const modeGRPC = "grpc"

// StatusSetter should be implemented by a service that, when the status of a
// registered target change, needs to be notified of that change.
type StatusSetter interface {
	SetStatus(ctx context.Context, childName string, up bool)
}

// StatusUpdater should be implemented by a service that, when its status
// changes (e.g. all if its children are down), needs to propagate upwards (to
// their parent(s)) that change.
type StatusUpdater interface {
	RegisterStatusUpdater(fn func(up bool)) error
}

type metricsHealthCheck interface {
	ServiceServerUpGauge() gokitmetrics.Gauge
}

type target struct {
	targetURL *url.URL
	name      string
}

type targetState struct {
	target     target
	status     healthStatus
	checking   bool
	generation uint64
}

type ServiceHealthChecker struct {
	balancer StatusSetter
	info     *runtime.ServiceInfo

	config            *dynamic.ServerHealthCheck
	interval          time.Duration
	unhealthyInterval time.Duration
	timeout           time.Duration
	fails             int
	passes            int

	metrics metricsHealthCheck

	client *http.Client

	targetsMu sync.Mutex
	targets   map[string]*targetState

	serviceName string
}

func NewServiceHealthChecker(ctx context.Context, metrics metricsHealthCheck, config *dynamic.ServerHealthCheck, service StatusSetter, info *runtime.ServiceInfo, transport http.RoundTripper, targets map[string]*url.URL, serviceName string) *ServiceHealthChecker {
	logger := log.Ctx(ctx)

	interval := time.Duration(config.Interval)
	if interval <= 0 {
		logger.Error().Msg("Health check interval smaller than zero, default value will be used instead.")
		interval = time.Duration(dynamic.DefaultHealthCheckInterval)
	}

	// If the unhealthyInterval option is not set, we use the interval option value,
	// to check the unhealthy targets as often as the healthy ones.
	var unhealthyInterval time.Duration
	if config.UnhealthyInterval == nil {
		unhealthyInterval = interval
	} else {
		unhealthyInterval = time.Duration(*config.UnhealthyInterval)
		if unhealthyInterval <= 0 {
			logger.Error().Msg("Health check unhealthy interval smaller than zero, default value will be used instead.")
			unhealthyInterval = time.Duration(dynamic.DefaultHealthCheckInterval)
		}
	}

	timeout := time.Duration(config.Timeout)
	if timeout <= 0 {
		logger.Error().Msg("Health check timeout smaller than zero, default value will be used instead.")
		timeout = time.Duration(dynamic.DefaultHealthCheckTimeout)
	}

	fails := config.Fails
	if fails < 0 {
		logger.Error().Msg("Health check fails smaller than one, default value will be used instead.")
		fails = 1
	} else if fails == 0 {
		fails = 1
	}

	passes := config.Passes
	if passes < 0 {
		logger.Error().Msg("Health check passes smaller than one, default value will be used instead.")
		passes = 1
	} else if passes == 0 {
		passes = 1
	}

	client := &http.Client{
		Transport: transport,
	}

	if config.FollowRedirects != nil && !*config.FollowRedirects {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	targetStates := make(map[string]*targetState, len(targets))
	for name, targetURL := range targets {
		targetStates[name] = &targetState{
			target: target{
				targetURL: targetURL,
				name:      name,
			},
			status: healthStatus{up: true},
		}
	}

	return &ServiceHealthChecker{
		balancer:          service,
		info:              info,
		config:            config,
		interval:          interval,
		unhealthyInterval: unhealthyInterval,
		timeout:           timeout,
		fails:             fails,
		passes:            passes,
		targets:           targetStates,
		serviceName:       serviceName,
		client:            client,
		metrics:           metrics,
	}
}

func (shc *ServiceHealthChecker) Launch(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() {
		shc.healthcheck(ctx, false, shc.unhealthyInterval)
	})

	shc.healthcheck(ctx, true, shc.interval)
	wg.Wait()
}

// MarkUnhealthy synchronizes an external unhealthy transition (such as passive health check removal)
// with the active checker state, balancer, runtime info, and metrics.
func (shc *ServiceHealthChecker) MarkUnhealthy(ctx context.Context, targetName string) {
	shc.targetsMu.Lock()
	defer shc.targetsMu.Unlock()

	state := shc.findTargetStateLocked(targetName)
	if state == nil {
		shc.applyStatusValues(ctx, targetName, targetName, false)
		return
	}

	state.status.up = false
	state.status.failures = 0
	state.status.passes = 0
	state.generation++

	shc.applyStatus(ctx, state.target, false)
}

func (shc *ServiceHealthChecker) healthcheck(ctx context.Context, healthy bool, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-ticker.C:
			// Snapshot targets matching this loop's state so a target moved during
			// the tick is not checked again in the same pass.
			targetNames := shc.snapshotTargetNames(healthy)

			for _, name := range targetNames {
				select {
				case <-ctx.Done():
					return
				default:
				}

				target, generation, ok := shc.startCheck(name, healthy)
				if !ok {
					continue
				}

				if err := shc.executeHealthCheck(ctx, shc.config, target.targetURL); err != nil {
					// The context is canceled when the dynamic configuration is refreshed.
					if errors.Is(err, context.Canceled) {
						shc.finishCheck(target.name)
						return
					}

					result, ignored := shc.handleHealthCheckResult(ctx, target, generation, false)
					if ignored {
						continue
					}

					event := log.Ctx(ctx).Warn().
						Str("targetURL", target.targetURL.String()).
						Err(err)
					if !result.update {
						event.
							Int("currentFailures", result.count).
							Int("failureThreshold", result.threshold).
							Msg("Health check failed, failure threshold not reached.")
						continue
					}

					event.Msg("Health check failed.")
					continue
				}

				result, ignored := shc.handleHealthCheckResult(ctx, target, generation, true)
				if ignored {
					continue
				}

				if !result.update {
					log.Ctx(ctx).Info().
						Str("targetURL", target.targetURL.String()).
						Int("currentPasses", result.count).
						Int("passThreshold", result.threshold).
						Msg("Health check succeeded, pass threshold not reached.")
				}
			}
		}
	}
}

func (shc *ServiceHealthChecker) snapshotTargetNames(healthy bool) []string {
	shc.targetsMu.Lock()
	defer shc.targetsMu.Unlock()

	var names []string
	for name, state := range shc.targets {
		if state.status.up == healthy && !state.checking {
			names = append(names, name)
		}
	}

	return names
}

func (shc *ServiceHealthChecker) startCheck(name string, healthy bool) (target, uint64, bool) {
	shc.targetsMu.Lock()
	defer shc.targetsMu.Unlock()

	state := shc.targets[name]
	if state == nil || state.checking || state.status.up != healthy {
		return target{}, 0, false
	}

	state.checking = true
	return state.target, state.generation, true
}

func (shc *ServiceHealthChecker) finishCheck(name string) {
	shc.targetsMu.Lock()
	defer shc.targetsMu.Unlock()

	if state := shc.targets[name]; state != nil {
		state.checking = false
	}
}

func (shc *ServiceHealthChecker) handleHealthCheckResult(ctx context.Context, target target, generation uint64, up bool) (healthStatusResult, bool) {
	shc.targetsMu.Lock()
	defer shc.targetsMu.Unlock()

	if shc.targets == nil {
		shc.targets = make(map[string]*targetState)
	}

	state := shc.targets[target.name]
	if state == nil {
		state = &targetState{
			target: target,
			status: healthStatus{up: true},
		}
		shc.targets[target.name] = state
	}

	state.checking = false

	// Ignore results from probes started before an external unhealthy transition.
	if state.generation != generation {
		return healthStatusResult{}, true
	}

	result := state.status.observe(up, shc.fails, shc.passes)
	if !result.update {
		return result, false
	}

	shc.applyStatus(ctx, state.target, up)

	return result, false
}

func (shc *ServiceHealthChecker) findTargetStateLocked(targetName string) *targetState {
	if state := shc.targets[targetName]; state != nil {
		return state
	}

	for _, state := range shc.targets {
		if state.target.targetURL != nil && state.target.targetURL.String() == targetName {
			return state
		}
	}

	return nil
}

func (shc *ServiceHealthChecker) applyStatus(ctx context.Context, target target, up bool) {
	targetURL := target.name
	if target.targetURL != nil {
		targetURL = target.targetURL.String()
	}

	shc.applyStatusValues(ctx, target.name, targetURL, up)
}

func (shc *ServiceHealthChecker) applyStatusValues(ctx context.Context, targetName, targetURL string, up bool) {
	if shc.balancer != nil {
		shc.balancer.SetStatus(ctx, targetName, up)
	}

	statusStr := runtime.StatusDown
	serverUpMetricValue := float64(0)
	if up {
		statusStr = runtime.StatusUp
		serverUpMetricValue = float64(1)
	}

	if shc.info != nil {
		shc.info.UpdateServerStatus(targetURL, statusStr)
	}

	if shc.metrics != nil {
		shc.metrics.ServiceServerUpGauge().
			With("service", shc.serviceName, "url", targetURL).
			Set(serverUpMetricValue)
	}
}

func (shc *ServiceHealthChecker) executeHealthCheck(ctx context.Context, config *dynamic.ServerHealthCheck, target *url.URL) error {
	ctx, cancel := context.WithDeadline(ctx, time.Now().Add(shc.timeout))
	defer cancel()

	switch config.Mode {
	case modeGRPC:
		if err := shc.checkHealthGRPC(ctx, target); err != nil {
			return fmt.Errorf("checking gRPC health: %w", err)
		}
	default:
		if err := shc.checkHealthHTTP(ctx, target); err != nil {
			return fmt.Errorf("checking HTTP health: %w", err)
		}
	}

	return nil
}

// checkHealthHTTP returns an error with a meaningful description if the health check failed.
// Dedicated to HTTP servers.
func (shc *ServiceHealthChecker) checkHealthHTTP(ctx context.Context, target *url.URL) error {
	req, err := shc.newRequest(ctx, target)
	if err != nil {
		return fmt.Errorf("create HTTP request: %w", err)
	}

	resp, err := shc.client.Do(req)
	if err != nil {
		return fmt.Errorf("HTTP request failed: %w", err)
	}

	defer resp.Body.Close()

	if shc.config.Status == 0 && (resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusBadRequest) {
		return fmt.Errorf("received error status code: %v", resp.StatusCode)
	}

	if shc.config.Status != 0 && shc.config.Status != resp.StatusCode {
		return fmt.Errorf("received error status code: %v expected status code: %v", resp.StatusCode, shc.config.Status)
	}

	return nil
}

func (shc *ServiceHealthChecker) newRequest(ctx context.Context, target *url.URL) (*http.Request, error) {
	pathURL, err := url.Parse(shc.config.Path)
	if err != nil {
		return nil, fmt.Errorf("parsing health check path: %w", err)
	}

	if pathURL.Host != "" || pathURL.Scheme != "" {
		return nil, fmt.Errorf("health check path must be a relative URL, got: %q", shc.config.Path)
	}

	u, err := target.Parse(shc.config.Path)
	if err != nil {
		return nil, err
	}

	if len(shc.config.Scheme) > 0 {
		u.Scheme = shc.config.Scheme
	}

	if shc.config.Port != 0 {
		u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(shc.config.Port))
	}

	req, err := http.NewRequestWithContext(ctx, shc.config.Method, u.String(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}

	if shc.config.Hostname != "" {
		req.Host = shc.config.Hostname
	}

	for k, v := range shc.config.Headers {
		req.Header.Set(k, v)
	}

	return req, nil
}

// checkHealthGRPC returns an error with a meaningful description if the health check failed.
// Dedicated to gRPC servers implementing gRPC Health Checking Protocol v1.
func (shc *ServiceHealthChecker) checkHealthGRPC(ctx context.Context, serverURL *url.URL) error {
	port := serverURL.Port()
	if shc.config.Port != 0 {
		port = strconv.Itoa(shc.config.Port)
	}

	serverAddr := net.JoinHostPort(serverURL.Hostname(), port)

	var opts []grpc.DialOption
	switch shc.config.Scheme {
	case "http", "h2c", "":
		opts = append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	conn, err := grpc.DialContext(ctx, serverAddr, opts...)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("fail to connect to %s within %s: %w", serverAddr, shc.config.Timeout, err)
		}
		return fmt.Errorf("fail to connect to %s: %w", serverAddr, err)
	}
	defer func() { _ = conn.Close() }()

	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		if stat, ok := status.FromError(err); ok {
			switch stat.Code() {
			case codes.Unimplemented:
				return fmt.Errorf("gRPC server does not implement the health protocol: %w", err)
			case codes.DeadlineExceeded:
				return fmt.Errorf("gRPC health check timeout: %w", err)
			case codes.Canceled:
				return context.Canceled
			}
		}

		return fmt.Errorf("gRPC health check failed: %w", err)
	}

	if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("received gRPC status code: %v", resp.GetStatus())
	}

	return nil
}

type PassiveServiceHealthChecker struct {
	serviceName string
	balancer    StatusSetter
	metrics     metricsHealthCheck

	maxFailedAttempts   int
	failureWindow       ptypes.Duration
	activeHealthChecker *ServiceHealthChecker

	failuresMu sync.RWMutex
	failures   map[string][]time.Time

	timersGroup singleflight.Group
	timers      sync.Map
}

func NewPassiveHealthChecker(serviceName string, balancer StatusSetter, maxFailedAttempts int, failureWindow ptypes.Duration, activeHealthChecker *ServiceHealthChecker, metrics metricsHealthCheck) *PassiveServiceHealthChecker {
	return &PassiveServiceHealthChecker{
		serviceName:         serviceName,
		balancer:            balancer,
		failures:            make(map[string][]time.Time),
		maxFailedAttempts:   maxFailedAttempts,
		failureWindow:       failureWindow,
		activeHealthChecker: activeHealthChecker,
		metrics:             metrics,
	}
}

func (p *PassiveServiceHealthChecker) WrapHandler(ctx context.Context, next http.Handler, targetURL string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var backendCalled bool
		trace := &httptrace.ClientTrace{
			WroteHeaders: func() {
				backendCalled = true
			},
			WroteRequest: func(httptrace.WroteRequestInfo) {
				backendCalled = true
			},
		}
		clientTraceCtx := httptrace.WithClientTrace(req.Context(), trace)

		codeCatcher := &codeCatcher{
			ResponseWriter: rw,
		}

		next.ServeHTTP(codeCatcher, req.WithContext(clientTraceCtx))

		if backendCalled && codeCatcher.statusCode < http.StatusInternalServerError {
			p.failuresMu.Lock()
			p.failures[targetURL] = nil
			p.failuresMu.Unlock()
			return
		}

		p.failuresMu.Lock()
		p.failures[targetURL] = append(p.failures[targetURL], time.Now())
		p.failuresMu.Unlock()

		if p.healthy(targetURL) {
			return
		}

		// We need to guarantee that only one goroutine (request) will update the status and create a timer for the target.
		_, _, _ = p.timersGroup.Do(targetURL, func() (any, error) {
			// A timer is already running for this target;
			// it means that the target is already considered unhealthy.
			if _, ok := p.timers.Load(targetURL); ok {
				return nil, nil
			}

			// If the service has an active health check, synchronize the unhealthy
			// transition with it and let active probes handle recovery.
			if p.activeHealthChecker != nil {
				p.activeHealthChecker.MarkUnhealthy(ctx, targetURL)
				return nil, nil
			}

			p.balancer.SetStatus(ctx, targetURL, false)
			p.metrics.ServiceServerUpGauge().With("service", p.serviceName, "url", targetURL).Set(0)

			go func() {
				timer := time.NewTimer(time.Duration(p.failureWindow))
				defer timer.Stop()

				p.timers.Store(targetURL, timer)

				select {
				case <-ctx.Done():
				case <-timer.C:
					p.timers.Delete(targetURL)

					p.balancer.SetStatus(ctx, targetURL, true)
					p.metrics.ServiceServerUpGauge().With("service", p.serviceName, "url", targetURL).Set(1)
				}
			}()

			return nil, nil
		})
	})
}

func (p *PassiveServiceHealthChecker) healthy(targetURL string) bool {
	windowStart := time.Now().Add(-time.Duration(p.failureWindow))

	p.failuresMu.Lock()
	defer p.failuresMu.Unlock()

	// Filter failures within the sliding window.
	failures := p.failures[targetURL]
	for i, t := range failures {
		if t.After(windowStart) {
			p.failures[targetURL] = failures[i:]
			break
		}
	}

	// Check if failures exceed maxFailedAttempts.
	return len(p.failures[targetURL]) < p.maxFailedAttempts
}

type codeCatcher struct {
	http.ResponseWriter

	statusCode int
}

func (c *codeCatcher) WriteHeader(statusCode int) {
	// Here we allow the overriding of the status code,
	// for the health check we care about the last status code written.
	c.statusCode = statusCode
	c.ResponseWriter.WriteHeader(statusCode)
}

func (c *codeCatcher) Write(bytes []byte) (int, error) {
	// At the time of writing, if the status code is not set,
	// or set to an informational status code (1xx),
	// we set it to http.StatusOK (200).
	if c.statusCode < http.StatusOK {
		c.statusCode = http.StatusOK
	}

	return c.ResponseWriter.Write(bytes)
}

// Unwrap exposes the underlying ResponseWriter for http.ResponseController.
func (c *codeCatcher) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

package tcp

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/healthcheck"
	"github.com/traefik/traefik/v3/pkg/server/provider"
	"github.com/traefik/traefik/v3/pkg/tcp"
)

func TestManager_BuildTCP(t *testing.T) {
	testCases := []struct {
		desc           string
		serviceName    string
		configs        map[string]*runtime.TCPServiceInfo
		stConfigs      map[string]*dynamic.TCPServersTransport
		providerName   string
		expectedError  string
		expectedStatus string
		expectedErrs   []string
	}{
		{
			desc:          "without configuration",
			serviceName:   "test",
			configs:       nil,
			expectedError: `the service "test" does not exist`,
		},
		{
			desc:        "missing lb configuration",
			serviceName: "test",
			configs: map[string]*runtime.TCPServiceInfo{
				"test": {
					TCPService: &dynamic.TCPService{},
				},
			},
			expectedError: `the service "test" does not have any type defined`,
		},
		{
			desc:        "no such host, server is skipped, error is logged",
			serviceName: "test",
			stConfigs:   map[string]*dynamic.TCPServersTransport{"default@internal": {}},
			configs: map[string]*runtime.TCPServiceInfo{
				"test": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{Address: "test:31"},
							},
						},
					},
				},
			},
		},
		{
			desc:        "invalid IP address, server is skipped, error is logged",
			serviceName: "test",
			configs: map[string]*runtime.TCPServiceInfo{
				"test": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{Address: "foobar"},
							},
						},
					},
				},
			},
		},
		{
			desc:        "Simple service name",
			serviceName: "serviceName",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{},
					},
				},
			},
		},
		{
			desc:        "Service name with provider",
			serviceName: "serviceName@provider-1",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{},
					},
				},
			},
		},
		{
			desc:        "Service name with provider in context",
			serviceName: "serviceName",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "Server with correct host:port as address",
			serviceName: "serviceName",
			stConfigs:   map[string]*dynamic.TCPServersTransport{"default@internal": {}},
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "foobar.com:80",
								},
							},
						},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "Server with correct ip:port as address",
			serviceName: "serviceName",
			stConfigs:   map[string]*dynamic.TCPServersTransport{"default@internal": {}},
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "192.168.0.12:80",
								},
							},
						},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "empty server address, server is skipped, error is logged",
			serviceName: "serviceName",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "",
								},
							},
						},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "missing port in address with hostname, server is skipped, error is logged",
			serviceName: "serviceName",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "foobar.com",
								},
							},
						},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "missing port in address with ip, server is skipped, error is logged",
			serviceName: "serviceName",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "192.168.0.12",
								},
							},
						},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "user defined serversTransport reference",
			serviceName: "serviceName",
			stConfigs:   map[string]*dynamic.TCPServersTransport{"myServersTransport@provider-1": {}},
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "192.168.0.12:80",
								},
							},
							ServersTransport: "myServersTransport@provider-1",
						},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "user defined serversTransport reference not found",
			serviceName: "serviceName",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "192.168.0.12:80",
								},
							},
							ServersTransport: "myServersTransport@provider-1",
						},
					},
				},
			},
			providerName:  "provider-1",
			expectedError: "no transport configuration found for \"myServersTransport@provider-1\"",
		},
		{
			desc:        "WRR with healthcheck enabled",
			stConfigs:   map[string]*dynamic.TCPServersTransport{"default@internal": {}},
			serviceName: "serviceName",
			configs: map[string]*runtime.TCPServiceInfo{
				"serviceName@provider-1": {
					TCPService: &dynamic.TCPService{
						Weighted: &dynamic.TCPWeightedRoundRobin{
							Services: []dynamic.TCPWRRService{
								{Name: "foobar@provider-1", Weight: new(int)},
								{Name: "foobar2@provider-1", Weight: new(int)},
							},
							HealthCheck: &dynamic.HealthCheck{},
						},
					},
				},
				"foobar@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "192.168.0.12:80",
								},
							},
							HealthCheck: &dynamic.TCPServerHealthCheck{},
						},
					},
				},
				"foobar2@provider-1": {
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{
								{
									Address: "192.168.0.13:80",
								},
							},
							HealthCheck: &dynamic.TCPServerHealthCheck{},
						},
					},
				},
			},
			providerName: "provider-1",
		},
		{
			desc:        "negative weight in a weighted service",
			serviceName: "test",
			configs: map[string]*runtime.TCPServiceInfo{
				"test": {
					TCPService: &dynamic.TCPService{
						Weighted: &dynamic.TCPWeightedRoundRobin{
							Services: []dynamic.TCPWRRService{
								{Name: "child", Weight: new(-2)},
							},
						},
					},
				},
			},
			expectedError:  `invalid negative weight -2 for service "child"`,
			expectedStatus: runtime.StatusDisabled,
			expectedErrs:   []string{`invalid negative weight -2 for service "child"`},
		},
		{
			desc:        "child service error is reported on the parent weighted service",
			serviceName: "test",
			configs: map[string]*runtime.TCPServiceInfo{
				"test": {
					TCPService: &dynamic.TCPService{
						Weighted: &dynamic.TCPWeightedRoundRobin{
							Services: []dynamic.TCPWRRService{
								{Name: "child"},
							},
						},
					},
				},
			},
			expectedError:  `the service "child" does not exist`,
			expectedStatus: runtime.StatusDisabled,
			expectedErrs:   []string{`the service "child" does not exist`},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			dialerManager := tcp.NewDialerManager(nil)
			if test.stConfigs != nil {
				dialerManager.Update(test.stConfigs)
			}

			manager := NewManager(&runtime.Configuration{
				TCPServices: test.configs,
			}, dialerManager)

			ctx := t.Context()
			if len(test.providerName) > 0 {
				ctx = provider.AddInContext(ctx, "foobar@"+test.providerName)
			}

			handler, err := manager.BuildTCP(ctx, test.serviceName)

			if test.expectedError != "" {
				assert.EqualError(t, err, test.expectedError)
				require.Nil(t, handler)
			} else {
				assert.NoError(t, err)
				require.NotNil(t, handler)
			}

			if test.expectedStatus != "" {
				serviceInfo := test.configs[provider.GetQualifiedName(ctx, test.serviceName)]
				require.NotNil(t, serviceInfo)

				assert.Equal(t, test.expectedStatus, serviceInfo.Status)
				assert.Equal(t, test.expectedErrs, serviceInfo.Err)
			}
		})
	}
}

func TestManager_LaunchHealthCheck(t *testing.T) {
	testCases := []struct {
		desc      string
		services  []string
		providers []string
	}{
		{
			desc:      "service built twice",
			services:  []string{"foo@file"},
			providers: []string{"file", "file"},
		},
		{
			desc:      "services with the same name in two providers",
			services:  []string{"foo@file", "foo@docker"},
			providers: []string{"file", "docker"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)

			address := listener.Addr().String()
			require.NoError(t, listener.Close())

			configs := make(map[string]*runtime.TCPServiceInfo)
			for _, name := range test.services {
				configs[name] = &runtime.TCPServiceInfo{
					TCPService: &dynamic.TCPService{
						LoadBalancer: &dynamic.TCPServersLoadBalancer{
							Servers: []dynamic.TCPServer{{Address: address}},
							HealthCheck: &dynamic.TCPServerHealthCheck{
								Interval: ptypes.Duration(10 * time.Millisecond),
								Timeout:  ptypes.Duration(time.Second),
							},
						},
					},
				}
			}

			dialerManager := tcp.NewDialerManager(nil)
			dialerManager.Update(map[string]*dynamic.TCPServersTransport{"default@internal": {}})

			manager := NewManager(&runtime.Configuration{TCPServices: configs}, dialerManager)

			down := make([]chan struct{}, len(test.providers))
			for i, providerName := range test.providers {
				handler, err := manager.BuildTCP(provider.AddInContext(t.Context(), "router@"+providerName), "foo")
				require.NoError(t, err)

				updater, ok := handler.(healthcheck.StatusUpdater)
				require.True(t, ok)

				down[i] = make(chan struct{})
				require.NoError(t, updater.RegisterStatusUpdater(func(up bool) {
					if !up {
						close(down[i])
					}
				}))
			}

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			manager.LaunchHealthCheck(ctx)

			for i := range down {
				select {
				case <-down[i]:
				case <-time.After(5 * time.Second):
					t.Fatalf("handler %d was not updated by the health check", i)
				}
			}
		})
	}
}

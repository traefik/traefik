package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
)

func Test_hostSNIRule(t *testing.T) {
	testCases := []struct {
		desc             string
		hostnames        []gatev1.Hostname
		expectedRule     string
		expectedPriority int
		expectError      bool
	}{
		{
			desc:             "Empty",
			expectedRule:     `HostSNI("*")`,
			expectedPriority: 0,
		},
		{
			desc:             "Empty hostname",
			hostnames:        []gatev1.Hostname{""},
			expectedRule:     `HostSNI("*")`,
			expectedPriority: 0,
		},
		{
			desc:             "Supported wildcard",
			hostnames:        []gatev1.Hostname{"*.foo"},
			expectedRule:     `HostSNIRegexp("^[a-z0-9-\\.]+\\.foo$")`,
			expectedPriority: 4,
		},
		{
			desc:             "Some empty hostnames",
			hostnames:        []gatev1.Hostname{"foo", "", "bar"},
			expectedRule:     `HostSNI("foo") || HostSNI("bar")`,
			expectedPriority: 3,
		},
		{
			desc:             "Valid hostname",
			hostnames:        []gatev1.Hostname{"foo"},
			expectedRule:     `HostSNI("foo")`,
			expectedPriority: 3,
		},
		{
			desc:             "Multiple valid hostnames",
			hostnames:        []gatev1.Hostname{"foo", "bar"},
			expectedRule:     `HostSNI("foo") || HostSNI("bar")`,
			expectedPriority: 3,
		},
		{
			desc:             "Multiple valid hostnames with wildcard",
			hostnames:        []gatev1.Hostname{"bar.foo", "foo.foo", "*.foo"},
			expectedRule:     `HostSNI("bar.foo") || HostSNI("foo.foo") || HostSNIRegexp("^[a-z0-9-\\.]+\\.foo$")`,
			expectedPriority: 7,
		},
		{
			desc:             "Multiple overlapping hostnames",
			hostnames:        []gatev1.Hostname{"foo", "bar", "foo", "baz"},
			expectedRule:     `HostSNI("foo") || HostSNI("bar") || HostSNI("baz")`,
			expectedPriority: 3,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule, priority := hostSNIRule(test.hostnames)
			assert.Equal(t, test.expectedRule, rule)
			assert.Equal(t, test.expectedPriority, priority)
		})
	}
}

func TestLoadTLSRoutesDenyUnknownHostEntryPoints(t *testing.T) {
	t.Parallel()

	gwClass := &gatev1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "my-gateway-class"},
		Spec:       gatev1.GatewayClassSpec{ControllerName: controllerName},
	}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "whoamitcp", Namespace: "default"},
		Spec: corev1.ServiceSpec{
			ClusterIP: "10.10.10.1",
			Ports: []corev1.ServicePort{
				{Name: "tcp", Port: 9000, Protocol: corev1.ProtocolTCP},
			},
		},
	}

	gateway := &gatev1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Name: "my-gateway", Namespace: "default"},
		Spec: gatev1.GatewaySpec{
			GatewayClassName: "my-gateway-class",
			Listeners: []gatev1.Listener{
				{
					Name:     "web",
					Protocol: gatev1.HTTPProtocolType,
					Port:     80,
				},
				{
					Name:     "tls-unused",
					Protocol: gatev1.TLSProtocolType,
					Port:     9003,
					TLS: &gatev1.ListenerTLSConfig{
						Mode: new(gatev1.TLSModePassthrough),
					},
				},
				{
					Name:     "tls-b",
					Protocol: gatev1.TLSProtocolType,
					Port:     9002,
					Hostname: new(gatev1.Hostname("b.example.com")),
					TLS: &gatev1.ListenerTLSConfig{
						Mode: new(gatev1.TLSModePassthrough),
					},
				},
				{
					Name:     "tls-a",
					Protocol: gatev1.TLSProtocolType,
					Port:     9001,
					Hostname: new(gatev1.Hostname("*.a.example.com")),
					TLS: &gatev1.ListenerTLSConfig{
						Mode: new(gatev1.TLSModePassthrough),
					},
				},
			},
		},
	}

	makeTLSRoute := func(name, section string, hostname gatev1.Hostname) *gatev1.TLSRoute {
		return &gatev1.TLSRoute{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: gatev1.TLSRouteSpec{
				CommonRouteSpec: gatev1.CommonRouteSpec{
					ParentRefs: []gatev1.ParentReference{
						{
							Name:        "my-gateway",
							SectionName: new(gatev1.SectionName(section)),
						},
					},
				},
				Hostnames: []gatev1.Hostname{hostname},
				Rules: []gatev1.TLSRouteRule{
					{
						BackendRefs: []gatev1.BackendRef{
							{
								BackendObjectReference: gatev1.BackendObjectReference{
									Name: "whoamitcp",
									Port: new(gatev1.PortNumber(9000)),
								},
							},
						},
					},
				},
			},
		}
	}

	buildConfig := func(t *testing.T, gwObjs ...runtime.Object) *dynamic.Configuration {
		t.Helper()

		kubeClient := kubefake.NewClientset(svc)
		gwClient := newGatewaySimpleClientSet(t, gwObjs...)

		client := NewClient(&Provider{}, kubeClient, gwClient)
		eventCh, err := client.WatchAll(t.Context(), nil, make(chan struct{}))
		require.NoError(t, err)
		<-eventCh

		p := Provider{
			EntryPoints: map[string]Entrypoint{
				"web":        {Address: ":80"},
				"tls-a":      {Address: ":9001"},
				"tls-b":      {Address: ":9002"},
				"tls-unused": {Address: ":9003"},
			},
			k8sClient: client,
		}

		conf, _, err := p.BuildConfiguration(t.Context())
		require.NoError(t, err)
		return conf
	}

	t.Run("scopes deny-unknown-host to attached TLSRoute entry points sorted and deduplicated", func(t *testing.T) {
		t.Parallel()

		conf := buildConfig(
			t,
			gwClass,
			gateway,
			makeTLSRoute("tls-route-b", "tls-b", "b.example.com"),
			makeTLSRoute("tls-route-a1", "tls-a", "one.a.example.com"),
			makeTLSRoute("tls-route-a2", "tls-a", "two.a.example.com"),
		)

		denyRouter, ok := conf.TCP.Routers["deny-unknown-host"]
		require.True(t, ok)
		assert.Equal(t, []string{"tls-a", "tls-b"}, denyRouter.EntryPoints)
	})

	t.Run("does not create deny-unknown-host when no TLSRoute attaches", func(t *testing.T) {
		t.Parallel()

		conf := buildConfig(
			t,
			gwClass,
			gateway,
			makeTLSRoute("tls-route-unmatched", "nonexistent-listener", "c.example.com"),
		)

		_, hasRouter := conf.TCP.Routers["deny-unknown-host"]
		assert.False(t, hasRouter)
		_, hasService := conf.TCP.Services["deny-unknown-host"]
		assert.False(t, hasService)
	})
}

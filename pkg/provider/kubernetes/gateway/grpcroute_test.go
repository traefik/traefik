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

func Test_buildGRPCMatchRule(t *testing.T) {
	testCases := []struct {
		desc             string
		match            gatev1.GRPCRouteMatch
		hostnames        []gatev1.Hostname
		expectedRule     string
		expectedPriority int
		expectedError    bool
	}{
		{
			desc:             "Empty rule and matches",
			expectedRule:     `PathPrefix("/")`,
			expectedPriority: 15,
		},
		{
			desc:             "One Host rule without match",
			hostnames:        []gatev1.Hostname{"foo.com"},
			expectedRule:     `Host("foo.com") && PathPrefix("/")`,
			expectedPriority: 22,
		},
		{
			desc: "One GRPCRouteMatch with no GRPCHeaderMatch",
			match: gatev1.GRPCRouteMatch{
				Method: &gatev1.GRPCMethodMatch{
					Type:    new(gatev1.GRPCMethodMatchExact),
					Service: new("foo"),
					Method:  new("bar"),
				},
			},
			expectedRule:     `PathRegexp("/foo/bar")`,
			expectedPriority: 22,
		},
		{
			desc: "One GRPCRouteMatch with one GRPCHeaderMatch",
			match: gatev1.GRPCRouteMatch{
				Method: &gatev1.GRPCMethodMatch{
					Type:    new(gatev1.GRPCMethodMatchExact),
					Service: new("foo"),
					Method:  new("bar"),
				},
				Headers: []gatev1.GRPCHeaderMatch{
					{
						Type:  new(gatev1.GRPCHeaderMatchExact),
						Name:  "foo",
						Value: "bar",
					},
				},
			},
			expectedRule:     `PathRegexp("/foo/bar") && Header("foo","bar")`,
			expectedPriority: 45,
		},
		{
			desc:      "One GRPCRouteMatch with one GRPCHeaderMatch and one Host",
			hostnames: []gatev1.Hostname{"foo.com"},
			match: gatev1.GRPCRouteMatch{
				Method: &gatev1.GRPCMethodMatch{
					Type:    new(gatev1.GRPCMethodMatchExact),
					Service: new("foo"),
					Method:  new("bar"),
				},
				Headers: []gatev1.GRPCHeaderMatch{
					{
						Type:  new(gatev1.GRPCHeaderMatchExact),
						Name:  "foo",
						Value: "bar",
					},
				},
			},
			expectedRule:     `Host("foo.com") && PathRegexp("/foo/bar") && Header("foo","bar")`,
			expectedPriority: 52,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule, priority := buildGRPCMatchRule(test.hostnames, test.match)
			assert.Equal(t, test.expectedRule, rule)
			assert.Equal(t, test.expectedPriority, priority)
		})
	}
}

func Test_buildGRPCMethodRule(t *testing.T) {
	testCases := []struct {
		desc         string
		method       *gatev1.GRPCMethodMatch
		expectedRule string
	}{
		{
			desc:         "Empty",
			expectedRule: `PathPrefix("/")`,
		},
		{
			desc: "Exact service matching",
			method: &gatev1.GRPCMethodMatch{
				Type:    new(gatev1.GRPCMethodMatchExact),
				Service: new("foo"),
			},
			expectedRule: `PathRegexp("/foo/[^/]+")`,
		},
		{
			desc: "Exact method matching",
			method: &gatev1.GRPCMethodMatch{
				Type:   new(gatev1.GRPCMethodMatchExact),
				Method: new("bar"),
			},
			expectedRule: `PathRegexp("/[^/]+/bar")`,
		},
		{
			desc: "Regexp service matching",
			method: &gatev1.GRPCMethodMatch{
				Type:    new(gatev1.GRPCMethodMatchRegularExpression),
				Service: new("[^1-9/]"),
			},
			expectedRule: `PathRegexp("/[^1-9/]/[^/]+")`,
		},
		{
			desc: "Regexp method matching",
			method: &gatev1.GRPCMethodMatch{
				Type:   new(gatev1.GRPCMethodMatchRegularExpression),
				Method: new("[^1-9/]"),
			},
			expectedRule: `PathRegexp("/[^/]+/[^1-9/]")`,
		},
		{
			desc: "Regexp service and method matching",
			method: &gatev1.GRPCMethodMatch{
				Type:    new(gatev1.GRPCMethodMatchRegularExpression),
				Service: new("[^1-9/]"),
				Method:  new("[^1-9/]"),
			},
			expectedRule: `PathRegexp("/[^1-9/]/[^1-9/]")`,
		},
		{
			desc: "Exact type with dot in service name escapes dot",
			method: &gatev1.GRPCMethodMatch{
				Type:    new(gatev1.GRPCMethodMatchExact),
				Service: new("foo.bar"),
				Method:  new("Method"),
			},
			expectedRule: `PathRegexp("/foo\\.bar/Method")`,
		},
		{
			desc: "Nil type defaults to exact and escapes dot",
			method: &gatev1.GRPCMethodMatch{
				Type:    nil,
				Service: new("auth.api"),
				Method:  new("Login"),
			},
			expectedRule: `PathRegexp("/auth\\.api/Login")`,
		},
		{
			desc: "RegularExpression type preserves dot as regex wildcard",
			method: &gatev1.GRPCMethodMatch{
				Type:    new(gatev1.GRPCMethodMatchRegularExpression),
				Service: new("foo.bar"),
				Method:  new(".*"),
			},
			expectedRule: `PathRegexp("/foo.bar/.*")`,
		},
		{
			desc: "Exact type with neither service nor method uses full wildcard",
			method: &gatev1.GRPCMethodMatch{
				Type: new(gatev1.GRPCMethodMatchExact),
			},
			expectedRule: `PathRegexp("/[^/]+/[^/]+")`,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule := buildGRPCMethodRule(test.method)
			assert.Equal(t, test.expectedRule, rule)
		})
	}
}

func Test_buildGRPCHeaderRules(t *testing.T) {
	testCases := []struct {
		desc          string
		headers       []gatev1.GRPCHeaderMatch
		expectedRules []string
	}{
		{
			desc: "Empty",
		},
		{
			desc: "One exact match type",
			headers: []gatev1.GRPCHeaderMatch{
				{
					Type:  new(gatev1.GRPCHeaderMatchExact),
					Name:  "foo",
					Value: "bar",
				},
			},
			expectedRules: []string{`Header("foo","bar")`},
		},
		{
			desc: "One regexp match type",
			headers: []gatev1.GRPCHeaderMatch{
				{
					Type:  new(gatev1.GRPCHeaderMatchRegularExpression),
					Name:  "foo",
					Value: ".*",
				},
			},
			expectedRules: []string{`HeaderRegexp("foo",".*")`},
		},
		{
			desc: "One exact and regexp match type",
			headers: []gatev1.GRPCHeaderMatch{
				{
					Type:  new(gatev1.GRPCHeaderMatchExact),
					Name:  "foo",
					Value: "bar",
				},
				{
					Type:  new(gatev1.GRPCHeaderMatchRegularExpression),
					Name:  "foo",
					Value: ".*",
				},
			},
			expectedRules: []string{
				`Header("foo","bar")`,
				`HeaderRegexp("foo",".*")`,
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule := buildGRPCHeaderRules(test.headers)
			assert.Equal(t, test.expectedRules, rule)
		})
	}
}

func TestLoadGRPCRoutes_overlappingListeners(t *testing.T) {
	t.Parallel()

	makeListener := func(name, hostname string) gatev1.Listener {
		return gatev1.Listener{
			Name:     gatev1.SectionName(name),
			Hostname: new(gatev1.Hostname(hostname)),
			Port:     8443,
			Protocol: gatev1.HTTPSProtocolType,
			AllowedRoutes: &gatev1.AllowedRoutes{
				Namespaces: &gatev1.RouteNamespaces{
					From: new(gatev1.NamespacesFromAll),
				},
			},
			TLS: &gatev1.ListenerTLSConfig{
				Mode: new(gatev1.TLSModeTerminate),
				CertificateRefs: []gatev1.SecretObjectReference{
					{
						Group: new(gatev1.Group("")),
						Kind:  new(gatev1.Kind(kindSecret)),
						Name:  "tls-secret",
					},
				},
			},
		}
	}

	gwClass := &gatev1.GatewayClass{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gatev1.GroupVersion.String(),
			Kind:       "GatewayClass",
		},
		ObjectMeta: metav1.ObjectMeta{Name: "traefik"},
		Spec:       gatev1.GatewayClassSpec{ControllerName: controllerName},
	}

	gw := &gatev1.Gateway{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gatev1.GroupVersion.String(),
			Kind:       kindGateway,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-gateway",
			Namespace: "traefik",
		},
		Spec: gatev1.GatewaySpec{
			GatewayClassName: "traefik",
			Listeners: []gatev1.Listener{
				makeListener("wildcard-sub-example-com", "*.sub.example.com"),
				makeListener("wildcard-example-com", "*.example.com"),
			},
		},
	}

	route := &gatev1.GRPCRoute{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gatev1.GroupVersion.String(),
			Kind:       kindGRPCRoute,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "grpc-app",
			Namespace: "app",
		},
		Spec: gatev1.GRPCRouteSpec{
			CommonRouteSpec: gatev1.CommonRouteSpec{
				ParentRefs: []gatev1.ParentReference{
					{
						Namespace: new(gatev1.Namespace("traefik")),
						Name:      "my-gateway",
					},
				},
			},
			Hostnames: []gatev1.Hostname{"app.sub.example.com"},
			Rules: []gatev1.GRPCRouteRule{
				{
					BackendRefs: []gatev1.GRPCBackendRef{
						{
							BackendRef: gatev1.BackendRef{
								BackendObjectReference: gatev1.BackendObjectReference{
									Name: "grpc-app",
									Port: new(gatev1.PortNumber(8080)),
								},
							},
						},
					},
				},
			},
		},
	}

	k8sObjects := []runtime.Object{
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "tls-secret",
				Namespace: "traefik",
			},
			Data: map[string][]byte{
				"tls.crt": []byte(listenerCert),
				"tls.key": []byte(listenerKey),
			},
		},
		&corev1.Service{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: kindService},
			ObjectMeta: metav1.ObjectMeta{
				Name:      "grpc-app",
				Namespace: "app",
			},
			Spec: corev1.ServiceSpec{
				ClusterIP: "10.0.0.1",
				Ports: []corev1.ServicePort{
					{Name: "grpc", Port: 8080, Protocol: corev1.ProtocolTCP},
				},
			},
		},
	}

	gwClient := newGatewaySimpleClientSet(t, gwClass, gw, route)
	client := NewClient(&Provider{}, kubefake.NewClientset(k8sObjects...), gwClient)

	eventCh, err := client.WatchAll(t.Context(), nil, make(chan struct{}))
	require.NoError(t, err)
	<-eventCh

	p := Provider{
		EntryPoints:       map[string]Entrypoint{"websecure": {Address: ":8443"}},
		NativeLBByDefault: true,
		k8sClient:         client,
	}

	conf, _, err := p.BuildConfiguration(t.Context())
	require.NoError(t, err)

	uniq := uniqListener{epName: "websecure", protocol: gatev1.HTTPSProtocolType}
	subParentName := makeListenerRouterName(uniq, "*.sub.example.com")
	exampleParentName := makeListenerRouterName(uniq, "*.example.com")

	subParent, ok := conf.HTTP.Routers[subParentName]
	require.True(t, ok)
	assert.Equal(t, `Host("**.sub.example.com")`, subParent.Rule)
	assert.Contains(t, conf.TLS.Options, subParentName)

	exampleParent, ok := conf.HTTP.Routers[exampleParentName]
	require.True(t, ok)
	assert.Equal(t, `(Host("**.example.com")) && !(Host("**.sub.example.com"))`, exampleParent.Rule)
	assert.Contains(t, conf.TLS.Options, exampleParentName)

	expectedRule := `Host("app.sub.example.com") && PathPrefix("/")`
	childName := makeRouterName("grpcroute", expectedRule, "app", "grpc-app", "traefik", "my-gateway", "websecure", 0)
	childRouter, ok := conf.HTTP.Routers[childName]
	require.True(t, ok)
	assert.Equal(t, expectedRule, childRouter.Rule)
	assert.Equal(t, []string{subParentName, exampleParentName}, childRouter.ParentRefs)
	assert.Contains(t, childRouter.Metadata.Kubernetes.Sources, dynamic.KubernetesRef{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/0"})
	assert.Contains(t, childRouter.Metadata.Kubernetes.Sources, dynamic.KubernetesRef{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/1"})
}

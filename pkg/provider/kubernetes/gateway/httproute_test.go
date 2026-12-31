package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
)

func Test_buildHostRule(t *testing.T) {
	testCases := []struct {
		desc             string
		hostnames        []gatev1.Hostname
		expectedRule     string
		expectedPriority int
		expectErr        bool
	}{
		{
			desc:         "Empty (should not happen)",
			expectedRule: "",
		},
		{
			desc: "One Host",
			hostnames: []gatev1.Hostname{
				"Foo",
			},
			expectedRule:     `Host("Foo")`,
			expectedPriority: 3,
		},
		{
			desc: "Multiple Hosts",
			hostnames: []gatev1.Hostname{
				"Foo",
				"Bar",
				"Bir",
			},
			expectedRule:     `(Host("Foo") || Host("Bar") || Host("Bir"))`,
			expectedPriority: 3,
		},
		{
			desc: "Several Host and wildcard",
			hostnames: []gatev1.Hostname{
				"*.bar.foo",
				"bar.foo",
				"foo.foo",
			},
			expectedRule:     `(Host("**.bar.foo") || Host("bar.foo") || Host("foo.foo"))`,
			expectedPriority: 9,
		},
		{
			desc: "Host with wildcard",
			hostnames: []gatev1.Hostname{
				"*.bar.foo",
			},
			expectedRule:     `Host("**.bar.foo")`,
			expectedPriority: 9,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule, priority := buildHostRule(test.hostnames)
			assert.Equal(t, test.expectedRule, rule)
			assert.Equal(t, test.expectedPriority, priority)
		})
	}
}

func Test_buildMatchRule(t *testing.T) {
	testCases := []struct {
		desc             string
		match            gatev1.HTTPRouteMatch
		hostnames        []gatev1.Hostname
		expectedRule     string
		expectedPriority int
		expectedError    bool
	}{
		{
			desc:             "Empty rule and matches",
			expectedRule:     `PathPrefix("/")`,
			expectedPriority: 1,
		},
		{
			desc:             "One Host rule without match",
			hostnames:        []gatev1.Hostname{"foo.com"},
			expectedRule:     `Host("foo.com") && PathPrefix("/")`,
			expectedPriority: 8,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPHeaderMatch",
			match: gatev1.HTTPRouteMatch{
				Path: new(gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchPathPrefix),
					Value: new("/"),
				}),
				Headers: nil,
			},
			expectedRule:     `PathPrefix("/")`,
			expectedPriority: 1,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPHeaderMatch Type",
			match: gatev1.HTTPRouteMatch{
				Path: new(gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchPathPrefix),
					Value: new("/"),
				}),
				Headers: []gatev1.HTTPHeaderMatch{
					{Name: "foo", Value: "bar"},
				},
			},
			expectedRule:     `PathPrefix("/") && Header("foo","bar")`,
			expectedPriority: 101,
		},
		{
			desc:             "One HTTPRouteMatch with nil HTTPPathMatch",
			match:            gatev1.HTTPRouteMatch{Path: nil},
			expectedRule:     `PathPrefix("/")`,
			expectedPriority: 1,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPPathMatch Type",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  nil,
					Value: new("/foo/"),
				},
			},
			expectedRule:     `(Path("/foo") || PathPrefix("/foo/"))`,
			expectedPriority: 10500,
		},
		{
			desc: "One HTTPRouteMatch with nil HTTPPathMatch Values",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: nil,
				},
			},
			expectedRule:     `Path("/")`,
			expectedPriority: 100000,
		},
		{
			desc: "One Path",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: new("/foo/"),
				},
			},
			expectedRule:     `Path("/foo/")`,
			expectedPriority: 100000,
		},
		{
			desc: "Path && Header",
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: new("/foo/"),
				},
				Headers: []gatev1.HTTPHeaderMatch{
					{
						Type:  new(gatev1.HeaderMatchExact),
						Name:  "my-header",
						Value: "foo",
					},
				},
			},
			expectedRule:     `Path("/foo/") && Header("my-header","foo")`,
			expectedPriority: 100100,
		},
		{
			desc:      "Host && Path && Header",
			hostnames: []gatev1.Hostname{"foo.com"},
			match: gatev1.HTTPRouteMatch{
				Path: &gatev1.HTTPPathMatch{
					Type:  new(gatev1.PathMatchExact),
					Value: new("/foo/"),
				},
				Headers: []gatev1.HTTPHeaderMatch{
					{
						Type:  new(gatev1.HeaderMatchExact),
						Name:  "my-header",
						Value: "foo",
					},
				},
			},
			expectedRule:     `Host("foo.com") && Path("/foo/") && Header("my-header","foo")`,
			expectedPriority: 100107,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			rule, priority := buildMatchRule(test.hostnames, test.match)
			assert.Equal(t, test.expectedRule, rule)
			assert.Equal(t, test.expectedPriority, priority)
		})
	}
}

func Test_createCORS(t *testing.T) {
	testCases := []struct {
		desc     string
		filter   *gatev1.HTTPCORSFilter
		expected *dynamic.Middleware
	}{
		{
			desc:   "Empty filter",
			filter: &gatev1.HTTPCORSFilter{},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlMaxAge: new(int64(0)),
				},
			},
		},
		{
			desc: "Plain origins",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://foo.example.com", "https://bar.example.com"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginList: []string{"https://foo.example.com", "https://bar.example.com"},
					AccessControlMaxAge:          new(int64(0)),
				},
			},
		},
		{
			desc: "Wildcard origin becomes catch-all regex",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"*"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginListRegex: []string{`.*`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "Origin with bare wildcard host",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://*"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginListRegex: []string{`^https://.*$`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "Origin with wildcard subdomain becomes regex",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://*.example.com"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginListRegex: []string{`^https://.*\.example\.com$`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "Mixed plain and wildcard origins",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins: []gatev1.CORSOrigin{"https://foo.example.com", "https://*.example.com"},
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowOriginList:      []string{"https://foo.example.com"},
					AccessControlAllowOriginListRegex: []string{`^https://.*\.example\.com$`},
					AccessControlMaxAge:               new(int64(0)),
				},
			},
		},
		{
			desc: "All fields set",
			filter: &gatev1.HTTPCORSFilter{
				AllowOrigins:     []gatev1.CORSOrigin{"https://foo.example.com"},
				AllowCredentials: new(true),
				AllowMethods:     []gatev1.HTTPMethodWithWildcard{"GET", "POST"},
				AllowHeaders:     []gatev1.HTTPHeaderName{"X-Foo", "X-Bar"},
				ExposeHeaders:    []gatev1.HTTPHeaderName{"X-Baz"},
				MaxAge:           600,
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowCredentials: true,
					AccessControlAllowOriginList:  []string{"https://foo.example.com"},
					AccessControlAllowMethods:     []string{"GET", "POST"},
					AccessControlAllowHeaders:     []string{"X-Foo", "X-Bar"},
					AccessControlExposeHeaders:    []string{"X-Baz"},
					AccessControlMaxAge:           new(int64(600)),
				},
			},
		},
		{
			desc: "AllowCredentials explicitly false",
			filter: &gatev1.HTTPCORSFilter{
				AllowCredentials: new(false),
			},
			expected: &dynamic.Middleware{
				Headers: &dynamic.Headers{
					AccessControlAllowCredentials: false,
					AccessControlMaxAge:           new(int64(0)),
				},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			filterSource := dynamic.KubernetesRef{Kind: "HTTPRoute", Name: "route", Path: "/spec/rules/0/filters/0"}
			test.expected.Metadata = k8s.NewMetadata(filterSource)

			assert.Equal(t, test.expected, createCORS(test.filter, filterSource))
		})
	}
}

func Test_loadRequestMirror(t *testing.T) {
	testCases := []struct {
		desc                string
		filter              gatev1.HTTPRequestMirrorFilter
		expectedNumerator   int64
		expectedDenominator int64
	}{
		{
			desc:                "no percent nor fraction",
			expectedNumerator:   1,
			expectedDenominator: 1,
		},
		{
			desc:                "percent",
			filter:              gatev1.HTTPRequestMirrorFilter{Percent: new(int32(20))},
			expectedNumerator:   20,
			expectedDenominator: 100,
		},
		{
			desc:                "fraction",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 25, Denominator: new(int32(50))}},
			expectedNumerator:   25,
			expectedDenominator: 50,
		},
		{
			desc:                "fraction with default denominator",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 42}},
			expectedNumerator:   42,
			expectedDenominator: 100,
		},
		{
			desc:                "fraction below one percent",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 5, Denominator: new(int32(1000))}},
			expectedNumerator:   5,
			expectedDenominator: 1000,
		},
		{
			desc:                "numerator greater than denominator",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 3, Denominator: new(int32(2))}},
			expectedNumerator:   2,
			expectedDenominator: 2,
		},
		{
			desc:                "invalid denominator",
			filter:              gatev1.HTTPRequestMirrorFilter{Fraction: &gatev1.Fraction{Numerator: 1, Denominator: new(int32(0))}},
			expectedNumerator:   0,
			expectedDenominator: 1,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			// A cross-provider backend reference is loaded without any Kubernetes resource.
			test.filter.BackendRef = gatev1.BackendObjectReference{
				Group: new(gatev1.Group("traefik.io")),
				Kind:  new(gatev1.Kind("TraefikService")),
				Name:  "mirror@file",
			}
			route := &gatev1.HTTPRoute{Namespace: "default"}
			conf := &dynamic.Configuration{HTTP: &dynamic.HTTPConfiguration{
				Middlewares: map[string]*dynamic.Middleware{},
				Services:    map[string]*dynamic.Service{},
			}}

			filterSource := dynamic.KubernetesRef{Kind: "HTTPRoute", Name: "route", Path: "/spec/rules/0/filters/0"}

			var p Provider
			middleware, err := p.loadRequestMirror(t.Context(), "gateway", "default", gatewayListener{}, conf, "mirror", route, filterSource, &test.filter, nil, nil)
			require.NoError(t, err)

			expected := &dynamic.Middleware{
				RequestMirror: &dynamic.RequestMirror{
					Service:     "mirror@file",
					Numerator:   test.expectedNumerator,
					Denominator: test.expectedDenominator,
				},
				Metadata: k8s.NewMetadata(filterSource),
			}
			assert.Equal(t, expected, middleware)
		})
	}
}

func Test_mergeHTTPConfiguration(t *testing.T) {
	t.Parallel()

	// Backing slice with spare capacity ensures merging does not mutate the caller's slice.
	originalParents := make([]string, 2, 4)
	originalParents[0] = "parent-a"
	originalParents[1] = "parent-c"

	listenerSourceA := dynamic.KubernetesRef{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/0"}
	listenerSourceB := dynamic.KubernetesRef{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/1"}
	routeParentRef := dynamic.KubernetesRef{Group: groupGateway, Version: "v1", Kind: kindHTTPRoute, Namespace: "app", Name: "app", Path: "/spec/parentRefs/0"}

	to := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers: map[string]*dynamic.Router{
				"shared-router": {
					Rule:       `Host("app.sub.example.com") && PathPrefix("/")`,
					Service:    "shared-router-wrr",
					ParentRefs: originalParents,
					Metadata:   k8s.NewMetadata(routeParentRef, listenerSourceA),
				},
			},
			Middlewares:       map[string]*dynamic.Middleware{},
			Services:          map[string]*dynamic.Service{},
			ServersTransports: map[string]*dynamic.ServersTransport{},
		},
	}

	from := &dynamic.Configuration{
		HTTP: &dynamic.HTTPConfiguration{
			Routers: map[string]*dynamic.Router{
				"shared-router": {
					Rule:       `Host("app.sub.example.com") && PathPrefix("/")`,
					Service:    "shared-router-wrr",
					ParentRefs: []string{"parent-c", "parent-b"},
					Metadata:   k8s.NewMetadata(routeParentRef, listenerSourceB),
				},
				"other-router": {
					Rule:       `Host("other.example.com")`,
					Service:    "other-router-wrr",
					ParentRefs: []string{"parent-b"},
				},
			},
			Middlewares:       map[string]*dynamic.Middleware{},
			Services:          map[string]*dynamic.Service{},
			ServersTransports: map[string]*dynamic.ServersTransport{},
		},
	}

	mergeHTTPConfiguration(from, to)

	sharedRouter := to.HTTP.Routers["shared-router"]
	require.NotNil(t, sharedRouter)
	assert.Equal(t, []string{"parent-a", "parent-c", "parent-b"}, sharedRouter.ParentRefs)
	assert.Equal(t, []string{"parent-a", "parent-c", ""}, originalParents[:3])
	assert.Equal(t, dynamic.KubernetesSources{listenerSourceA, listenerSourceB, routeParentRef}, sharedRouter.Metadata.Kubernetes.Sources)
	assert.Contains(t, to.HTTP.Routers, "other-router")
}

func TestLoadHTTPRoutes_overlappingListeners(t *testing.T) {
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

	testCases := []struct {
		desc                string
		listeners           []gatev1.Listener
		listenerSet         *gatev1.ListenerSet
		parentRefs          []gatev1.ParentReference
		expectedParentRefs  []string
		expectedListenerRef []dynamic.KubernetesRef
	}{
		{
			desc: "more specific wildcard listener declared first",
			listeners: []gatev1.Listener{
				makeListener("wildcard-sub-example-com", "*.sub.example.com"),
				makeListener("wildcard-example-com", "*.example.com"),
			},
			parentRefs: []gatev1.ParentReference{
				{
					Namespace: new(gatev1.Namespace("traefik")),
					Name:      "my-gateway",
				},
			},
			expectedParentRefs: []string{
				makeListenerRouterName(uniqListener{epName: "websecure", protocol: gatev1.HTTPSProtocolType}, "*.sub.example.com"),
				makeListenerRouterName(uniqListener{epName: "websecure", protocol: gatev1.HTTPSProtocolType}, "*.example.com"),
			},
			expectedListenerRef: []dynamic.KubernetesRef{
				{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/0"},
				{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/1"},
			},
		},
		{
			desc: "less specific wildcard listener declared first",
			listeners: []gatev1.Listener{
				makeListener("wildcard-example-com", "*.example.com"),
				makeListener("wildcard-sub-example-com", "*.sub.example.com"),
			},
			parentRefs: []gatev1.ParentReference{
				{
					Namespace: new(gatev1.Namespace("traefik")),
					Name:      "my-gateway",
				},
			},
			expectedParentRefs: []string{
				makeListenerRouterName(uniqListener{epName: "websecure", protocol: gatev1.HTTPSProtocolType}, "*.example.com"),
				makeListenerRouterName(uniqListener{epName: "websecure", protocol: gatev1.HTTPSProtocolType}, "*.sub.example.com"),
			},
			expectedListenerRef: []dynamic.KubernetesRef{
				{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/0"},
				{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/1"},
			},
		},
		{
			desc: "Gateway and ListenerSet overlapping listeners with same sectionName",
			listeners: []gatev1.Listener{
				makeListener("wildcard", "*.sub.example.com"),
			},
			listenerSet: &gatev1.ListenerSet{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatev1.GroupVersion.String(),
					Kind:       kindListenerSet,
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "my-listenerset",
					Namespace: "traefik",
				},
				Spec: gatev1.ListenerSetSpec{
					ParentRef: gatev1.ParentGatewayReference{
						Name: "my-gateway",
					},
					Listeners: []gatev1.ListenerEntry{
						gatev1.ListenerEntry(makeListener("wildcard", "*.example.com")),
					},
				},
			},
			parentRefs: []gatev1.ParentReference{
				{
					Namespace: new(gatev1.Namespace("traefik")),
					Name:      "my-gateway",
				},
				{
					Kind:      new(gatev1.Kind(kindListenerSet)),
					Namespace: new(gatev1.Namespace("traefik")),
					Name:      "my-listenerset",
				},
			},
			expectedParentRefs: []string{
				makeListenerRouterName(uniqListener{epName: "websecure", protocol: gatev1.HTTPSProtocolType}, "*.sub.example.com"),
				makeListenerRouterName(uniqListener{epName: "websecure", protocol: gatev1.HTTPSProtocolType}, "*.example.com"),
			},
			expectedListenerRef: []dynamic.KubernetesRef{
				{Group: groupGateway, Version: "v1", Kind: kindGateway, Namespace: "traefik", Name: "my-gateway", Path: "/spec/listeners/0"},
				{Group: groupGateway, Version: "v1", Kind: kindListenerSet, Namespace: "traefik", Name: "my-listenerset", Path: "/spec/listeners/0"},
			},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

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
					AllowedListeners: &gatev1.AllowedListeners{
						Namespaces: &gatev1.ListenerNamespaces{
							From: new(gatev1.NamespacesFromSame),
						},
					},
					Listeners: test.listeners,
				},
			}

			route := &gatev1.HTTPRoute{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatev1.GroupVersion.String(),
					Kind:       kindHTTPRoute,
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "app",
					Namespace: "app",
				},
				Spec: gatev1.HTTPRouteSpec{
					CommonRouteSpec: gatev1.CommonRouteSpec{
						ParentRefs: test.parentRefs,
					},
					Hostnames: []gatev1.Hostname{"app.sub.example.com"},
					Rules: []gatev1.HTTPRouteRule{
						{
							Matches: []gatev1.HTTPRouteMatch{
								{
									Path: &gatev1.HTTPPathMatch{
										Type:  new(gatev1.PathMatchPathPrefix),
										Value: new("/"),
									},
								},
							},
							BackendRefs: []gatev1.HTTPBackendRef{
								{
									BackendRef: gatev1.BackendRef{
										BackendObjectReference: gatev1.BackendObjectReference{
											Name: "app",
											Port: new(gatev1.PortNumber(80)),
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
						Name:      "app",
						Namespace: "app",
					},
					Spec: corev1.ServiceSpec{
						ClusterIP: "10.0.0.1",
						Ports: []corev1.ServicePort{
							{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP},
						},
					},
				},
			}

			gwObjects := []runtime.Object{gwClass, gw, route}
			if test.listenerSet != nil {
				gwObjects = append(gwObjects, test.listenerSet)
			}

			gwClient := newGatewaySimpleClientSet(t, gwObjects...)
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
			childName := makeRouterName("httproute", expectedRule, "app", "app", "traefik", "my-gateway", "websecure", 0)
			childRouter, ok := conf.HTTP.Routers[childName]
			require.True(t, ok)
			assert.Equal(t, expectedRule, childRouter.Rule)
			assert.Equal(t, test.expectedParentRefs, childRouter.ParentRefs)

			for _, ref := range test.expectedListenerRef {
				assert.Contains(t, childRouter.Metadata.Kubernetes.Sources, ref)
			}
		})
	}
}

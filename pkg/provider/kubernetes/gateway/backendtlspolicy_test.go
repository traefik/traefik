package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
	gatefake "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned/fake"
)

func TestProvider_BuildConfiguration_BackendTLSPolicyAncestors(t *testing.T) {
	setup := func(t *testing.T, p *Provider, fixture, namespace string) (*gatefake.Clientset, func() []gatev1.PolicyAncestorStatus) {
		t.Helper()

		k8sObjects, gwObjects := readResources(t, []string{"services.yml", fixture})
		kubeClient := kubefake.NewClientset(k8sObjects...)
		gwClient := newGatewaySimpleClientSet(t, gwObjects...)

		p.EntryPoints = map[string]Entrypoint{
			"web":   {Address: ":80"},
			"other": {Address: ":8080"},
			"tls":   {Address: ":9001"},
		}

		rebuild := func() []gatev1.PolicyAncestorStatus {
			t.Helper()

			// Start with a synced cache so the rebuild sees all preceding route and status changes.
			stopCh := make(chan struct{})
			defer close(stopCh)

			p.k8sClient = NewClient(p, kubeClient, gwClient)
			_, err := p.k8sClient.WatchAll(t.Context(), p.Namespaces, stopCh)
			require.NoError(t, err)

			_, report, err := p.BuildConfiguration(t.Context())
			require.NoError(t, err)
			report.Flush(t.Context(), p.k8sClient)

			policy, err := gwClient.GatewayV1().BackendTLSPolicies(namespace).Get(t.Context(), "policy-1", metav1.GetOptions{})
			require.NoError(t, err)
			return policy.Status.Ancestors
		}

		return gwClient, rebuild
	}

	t.Run("GRPCRoute removes its rules", func(t *testing.T) {
		t.Parallel()

		p := &Provider{Namespaces: []string{"default", "bar"}}
		client, rebuild := setup(t, p, "grpcroute/with_backend_tls_policy_cross_namespace.yml", "bar")
		ancestors := rebuild()
		require.Len(t, ancestors, 1)
		require.Equal(t, gatev1.ObjectName("my-gateway"), ancestors[0].AncestorRef.Name)

		routes := client.GatewayV1().GRPCRoutes("bar")
		route, err := routes.Get(t.Context(), "grpc-app-1", metav1.GetOptions{})
		require.NoError(t, err)
		route.Spec.Rules = nil
		_, err = routes.Update(t.Context(), route, metav1.UpdateOptions{})
		require.NoError(t, err)

		ancestors = rebuild()
		require.NotNil(t, ancestors)
		require.Empty(t, ancestors)

		client.ClearActions()
		rebuild()
		assertNoBackendTLSPolicyStatusUpdates(t, client)
	})

	t.Run("HTTPRoute switches Services", func(t *testing.T) {
		t.Parallel()

		client, rebuild := setup(t, &Provider{}, "httproute/with_backend_tls_policy_system.yml", "default")
		ancestors := rebuild()
		require.Len(t, ancestors, 1)
		require.Equal(t, gatev1.ObjectName("my-gateway"), ancestors[0].AncestorRef.Name)

		routes := client.GatewayV1().HTTPRoutes("default")
		route, err := routes.Get(t.Context(), "http-app-1", metav1.GetOptions{})
		require.NoError(t, err)
		route.Spec.Rules[0].BackendRefs[0].Name = "whoami2"
		route.Spec.Rules[0].BackendRefs[0].Port = new(gatev1.PortNumber(8080))
		_, err = routes.Update(t.Context(), route, metav1.UpdateOptions{})
		require.NoError(t, err)

		assert.Empty(t, rebuild())
	})

	t.Run("TLSRoute is deleted", func(t *testing.T) {
		t.Parallel()

		client, rebuild := setup(t, &Provider{}, "tlsroute/with_backend_tls_policy_system.yml", "default")
		ancestors := rebuild()
		require.Len(t, ancestors, 1)
		require.Equal(t, gatev1.ObjectName("my-gateway"), ancestors[0].AncestorRef.Name)

		err := client.GatewayV1().TLSRoutes("default").Delete(t.Context(), "tls-app-1", metav1.DeleteOptions{})
		require.NoError(t, err)

		assert.Empty(t, rebuild())
	})

	t.Run("preserves other controllers and Gateways outside the provider scope", func(t *testing.T) {
		t.Parallel()

		p := &Provider{Gateways: []NamespacedName{{Namespace: "default", Name: "my-gateway"}}}
		client, rebuild := setup(t, p, "httproute/with_gateway_backend_client_certificate_two_gateways.yml", "default")
		ancestors := rebuild()
		require.Len(t, ancestors, 1)
		require.Equal(t, gatev1.ObjectName("my-gateway"), ancestors[0].AncestorRef.Name)

		foreign := ancestors[0]
		foreign.ControllerName = "example.com/other-controller"
		unmanaged := ancestors[0]
		unmanaged.AncestorRef.Name = "my-other-gateway"

		policies := client.GatewayV1().BackendTLSPolicies("default")
		policy, err := policies.Get(t.Context(), "policy-1", metav1.GetOptions{})
		require.NoError(t, err)
		policy.Status.Ancestors = append(policy.Status.Ancestors, foreign, unmanaged)
		_, err = policies.UpdateStatus(t.Context(), policy, metav1.UpdateOptions{})
		require.NoError(t, err)

		err = client.GatewayV1().HTTPRoutes("default").Delete(t.Context(), "http-app-1", metav1.DeleteOptions{})
		require.NoError(t, err)

		require.ElementsMatch(t, []gatev1.PolicyAncestorStatus{foreign, unmanaged}, rebuild())

		client.ClearActions()
		rebuild()
		assertNoBackendTLSPolicyStatusUpdates(t, client)
	})

	t.Run("only one of two Gateways loses its route", func(t *testing.T) {
		t.Parallel()

		client, rebuild := setup(t, &Provider{}, "httproute/with_gateway_backend_client_certificate_two_gateways.yml", "default")
		routes := client.GatewayV1().HTTPRoutes("default")
		route, err := routes.Get(t.Context(), "http-app-1", metav1.GetOptions{})
		require.NoError(t, err)
		other := route.DeepCopy()
		other.Name = "http-app-2"
		other.Spec.ParentRefs = other.Spec.ParentRefs[1:]
		route.Spec.ParentRefs = route.Spec.ParentRefs[:1]
		_, err = routes.Update(t.Context(), route, metav1.UpdateOptions{})
		require.NoError(t, err)
		_, err = routes.Create(t.Context(), other, metav1.CreateOptions{})
		require.NoError(t, err)

		ancestors := rebuild()
		require.Len(t, ancestors, 2)
		require.ElementsMatch(t, []gatev1.ObjectName{"my-gateway", "my-other-gateway"}, []gatev1.ObjectName{ancestors[0].AncestorRef.Name, ancestors[1].AncestorRef.Name})

		err = routes.Delete(t.Context(), "http-app-1", metav1.DeleteOptions{})
		require.NoError(t, err)

		ancestors = rebuild()
		require.Len(t, ancestors, 1)
		assert.Equal(t, gatev1.ObjectName("my-other-gateway"), ancestors[0].AncestorRef.Name)
	})
}

func assertNoBackendTLSPolicyStatusUpdates(t *testing.T, client *gatefake.Clientset) {
	t.Helper()

	for _, action := range client.Actions() {
		assert.False(t, action.Matches("update", "backendtlspolicies/status"))
	}
}

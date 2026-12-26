package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
	gatev1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestProvider_ClearsStatusOfGatewaysNoLongerManaged(t *testing.T) {
	gatewayClass := &gatev1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "traefik"},
		Spec:       gatev1.GatewayClassSpec{ControllerName: controllerName},
	}

	gateway := &gatev1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Name: "my-gateway", Namespace: "default"},
		Spec: gatev1.GatewaySpec{
			GatewayClassName: "traefik",
			Listeners: []gatev1.Listener{{
				Name:     "http",
				Protocol: gatev1.HTTPProtocolType,
				Port:     80,
			}},
		},
		Status: gatev1.GatewayStatus{
			Conditions: []metav1.Condition{{
				Type:   "Foreign",
				Status: metav1.ConditionTrue,
			}},
			Listeners: []gatev1.ListenerStatus{{
				Name: "http",
				Conditions: []metav1.Condition{{
					Type:   "Foreign",
					Status: metav1.ConditionTrue,
				}},
			}},
		},
	}

	policy := &gatev1.BackendTLSPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "policy-1", Namespace: "default"},
		Status: gatev1.PolicyStatus{
			Ancestors: []gatev1.PolicyAncestorStatus{
				{
					AncestorRef: gatev1.ParentReference{
						Group:       ptr.To(gatev1.Group(groupGateway)),
						Kind:        ptr.To(gatev1.Kind(kindGateway)),
						Namespace:   ptr.To(gatev1.Namespace("default")),
						Name:        "my-gateway",
						SectionName: ptr.To(gatev1.SectionName("http")),
					},
					ControllerName: controllerName,
				},
				{
					AncestorRef: gatev1.ParentReference{
						Group:       ptr.To(gatev1.Group(groupGateway)),
						Kind:        ptr.To(gatev1.Kind(kindGateway)),
						Namespace:   ptr.To(gatev1.Namespace("default")),
						Name:        "my-gateway",
						SectionName: ptr.To(gatev1.SectionName("http")),
					},
					ControllerName: "other.io/controller",
				},
			},
		},
	}

	gwClient := newGatewaySimpleClientSet(t, gatewayClass, gateway, policy)
	client := NewClient(&Provider{}, kubefake.NewClientset(), gwClient)

	stopCh := make(chan struct{})
	t.Cleanup(func() { close(stopCh) })

	eventCh, err := client.WatchAll(t.Context(), nil, stopCh)
	require.NoError(t, err)
	<-eventCh

	p := Provider{
		EntryPoints:   map[string]Entrypoint{"http": {Address: ":9080"}},
		StatusAddress: &StatusAddress{IP: "1.2.3.4"},
		k8sClient:     client,
	}

	// The Gateway is managed by Traefik: its status is written and the
	// conditions owned by other controllers are preserved.
	_, statusReport, err := p.BuildConfiguration(t.Context())
	require.NoError(t, err)
	statusReport.Flush(t.Context(), client)

	gw, err := gwClient.GatewayV1().Gateways("default").Get(t.Context(), "my-gateway", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, gw.Status.Addresses, 1)
	assert.Equal(t, "1.2.3.4", gw.Status.Addresses[0].Value)
	assert.True(t, hasCondition(gw.Status.Conditions, "Foreign"))
	assert.True(t, hasCondition(gw.Status.Conditions, string(gatev1.GatewayConditionAccepted)))

	// Reflect the status written by the client in the informer cache, as the watch would.
	gwStore := client.factoriesGateway[""].Gateway().V1().Gateways().Informer().GetStore()
	require.NoError(t, gwStore.Update(gw))

	// The Gateway is migrated to another GatewayClass.
	gw, err = gwClient.GatewayV1().Gateways("default").Get(t.Context(), "my-gateway", metav1.GetOptions{})
	require.NoError(t, err)
	gw.Spec.GatewayClassName = "other-controller"
	_, err = gwClient.GatewayV1().Gateways("default").Update(t.Context(), gw, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, gwStore.Update(gw))

	_, statusReport, err = p.BuildConfiguration(t.Context())
	require.NoError(t, err)
	statusReport.Flush(t.Context(), client)

	// Traefik no longer manages the Gateway: its status fields and conditions are cleared,
	// while the conditions owned by other controllers are kept.
	gw, err = gwClient.GatewayV1().Gateways("default").Get(t.Context(), "my-gateway", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Empty(t, gw.Status.Addresses)
	assert.Nil(t, gw.Status.AttachedListenerSets)
	assert.False(t, hasCondition(gw.Status.Conditions, string(gatev1.GatewayConditionAccepted)))
	assert.False(t, hasCondition(gw.Status.Conditions, string(gatev1.GatewayConditionProgrammed)))
	assert.True(t, hasCondition(gw.Status.Conditions, "Foreign"))
	require.Len(t, gw.Status.Listeners, 1)
	assert.Equal(t, gatev1.SectionName("http"), gw.Status.Listeners[0].Name)
	assert.True(t, hasCondition(gw.Status.Listeners[0].Conditions, "Foreign"))
	assert.False(t, hasCondition(gw.Status.Listeners[0].Conditions, string(gatev1.ListenerConditionAccepted)))

	// Only the Traefik ancestors of the BackendTLSPolicy referencing the Gateway are cleared.
	policy, err = gwClient.GatewayV1().BackendTLSPolicies("default").Get(t.Context(), "policy-1", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, policy.Status.Ancestors, 1)
	assert.Equal(t, gatev1.GatewayController("other.io/controller"), policy.Status.Ancestors[0].ControllerName)
}

func hasCondition(conditions []metav1.Condition, conditionType string) bool {
	for _, condition := range conditions {
		if condition.Type == conditionType {
			return true
		}
	}

	return false
}

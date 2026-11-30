package crd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	traefikcrdfake "github.com/traefik/traefik/v3/pkg/provider/kubernetes/crd/generated/clientset/versioned/fake"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestClientIgnoresHelmOwnedConfigMaps(t *testing.T) {
	const namespace = "default"
	ca := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "ca"}}
	otherCA := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "other-ca", Labels: map[string]string{"owner": "other"}}}
	release := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "sh.helm.release.v1.example.v1", Labels: map[string]string{"owner": "helm"}}}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "backend", Labels: map[string]string{"owner": "helm"}}}
	kubeClient := kubefake.NewClientset(ca, otherCA, release, service)
	client := NewClient(&Provider{}, kubeClient, traefikcrdfake.NewClientset())

	_, err := client.WatchAll([]string{namespace}, t.Context().Done())
	require.NoError(t, err)

	for _, name := range []string{ca.Name, otherCA.Name} {
		_, found, err := client.GetConfigMap(namespace, name)
		assert.NoError(t, err)
		assert.True(t, found, name)
	}
	_, found, err := client.GetConfigMap(namespace, release.Name)
	assert.NoError(t, err)
	assert.False(t, found, release.Name)

	_, found, err = client.GetService(namespace, service.Name)
	assert.NoError(t, err)
	assert.True(t, found, service.Name)

	var watchSelectors []string
	require.Eventually(t, func() bool {
		for _, action := range kubeClient.Actions() {
			if action.Matches("watch", "configmaps") {
				watchSelectors = append(watchSelectors, action.(ktesting.WatchAction).GetWatchRestrictions().Labels.String())
			}
		}
		return len(watchSelectors) > 0
	}, time.Second, 10*time.Millisecond)
	for _, selector := range watchSelectors {
		assert.Equal(t, "owner!=helm", selector)
	}
}

func TestClientIgnoresHelmOwnedSecrets(t *testing.T) {
	secret := &corev1.Secret{
		Namespace: "default",
		Name:      "secret",
	}
	helmSecret := &corev1.Secret{
		Namespace: "default",
		Name:      "helm-secret",
		Labels: map[string]string{
			"owner": "helm",
		},
	}

	kubeClient := kubefake.NewClientset(helmSecret, secret)
	crdClient := traefikcrdfake.NewClientset()

	client := NewClient(&Provider{}, kubeClient, crdClient)

	stopCh := make(chan struct{})

	eventCh, err := client.WatchAll(nil, stopCh)
	require.NoError(t, err)

	select {
	case event := <-eventCh:
		secret, ok := event.(*corev1.Secret)
		require.True(t, ok)

		assert.NotEqual(t, "helm-secret", secret.Name)
	case <-time.After(50 * time.Millisecond):
		assert.Fail(t, "expected to receive event for secret")
	}

	select {
	case <-eventCh:
		assert.Fail(t, "received more than one event")
	case <-time.After(50 * time.Millisecond):
	}

	_, found, err := client.GetSecret("default", "secret")
	require.NoError(t, err)
	assert.True(t, found)

	_, found, err = client.GetSecret("default", "helm-secret")
	require.NoError(t, err)
	assert.False(t, found)
}

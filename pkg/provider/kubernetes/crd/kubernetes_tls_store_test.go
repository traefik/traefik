package crd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	traefikcrdfake "github.com/traefik/traefik/v3/pkg/provider/kubernetes/crd/generated/clientset/versioned/fake"
	"github.com/traefik/traefik/v3/pkg/provider/kubernetes/k8s"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestBuildConfigurationSharedCertificateAcrossTLSStores(t *testing.T) {
	k8sObjects, crdObjects := readResources(t, []string{"services.yml", "with_tls.yml"})
	crdObjects = append(crdObjects, k8s.MustParseYaml([]byte(`
apiVersion: traefik.io/v1alpha1
kind: TLSStore
metadata:
  name: extra-store
  namespace: default
spec:
  certificates:
    - secretName: supersecret
`))...)

	kubeClient := kubefake.NewClientset(k8sObjects...)
	crdClient := traefikcrdfake.NewClientset(crdObjects...)

	client := NewClient(&Provider{}, kubeClient, crdClient)

	stopCh := make(chan struct{})
	t.Cleanup(func() {
		close(stopCh)
	})

	eventCh, err := client.WatchAll([]string{"default"}, stopCh)
	require.NoError(t, err)

	select {
	case <-eventCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the initial Kubernetes event")
	}

	provider := Provider{}
	require.NoError(t, provider.Init())

	conf := provider.BuildConfiguration(t.Context(), client)

	require.Len(t, conf.TLS.Certificates, 1)
	assert.ElementsMatch(t, []string{"default", "default-extra-store"}, conf.TLS.Certificates[0].Stores)
}

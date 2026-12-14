package file

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
)

func writeFile(t *testing.T, name, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(name, []byte(content), 0o644))
}

// replaceFile writes content the way certificates are usually renewed: to a temporary file renamed over the old one.
func replaceFile(t *testing.T, name, content string) {
	t.Helper()

	tmp := name + ".tmp"
	writeFile(t, tmp, content)
	require.NoError(t, os.Rename(tmp, name))
}

func newCachedProvider(t *testing.T, directory string) *Provider {
	t.Helper()

	provider := &Provider{Directory: directory}
	require.NoError(t, provider.Init())

	return provider
}

func TestBuildCacheReadsReplacedCertificates(t *testing.T) {
	tempDir := t.TempDir()
	configDir := filepath.Join(tempDir, "dynamic")
	require.NoError(t, os.Mkdir(configDir, 0o755))

	certFile := filepath.Join(tempDir, "cert.pem")
	keyFile := filepath.Join(tempDir, "key.pem")
	writeFile(t, certFile, "CERT1")
	writeFile(t, keyFile, "KEY1")

	writeFile(t, filepath.Join(configDir, "certs.yml"), `
tls:
  certificates:
    - certFile: `+certFile+`
      keyFile: `+keyFile+`
`)

	provider := newCachedProvider(t, configDir)

	configuration, err := provider.buildConfiguration()
	require.NoError(t, err)
	require.Len(t, configuration.TLS.Certificates, 1)
	assert.Equal(t, "CERT1", configuration.TLS.Certificates[0].Certificate.CertFile.String())
	assert.Equal(t, "KEY1", configuration.TLS.Certificates[0].Certificate.KeyFile.String())

	// The configuration file is unchanged, only the certificate files are renewed.
	replaceFile(t, certFile, "CERT2")
	replaceFile(t, keyFile, "KEY2")

	configuration, err = provider.buildConfiguration()
	require.NoError(t, err)
	require.Len(t, configuration.TLS.Certificates, 1)
	assert.Equal(t, "CERT2", configuration.TLS.Certificates[0].Certificate.CertFile.String())
	assert.Equal(t, "KEY2", configuration.TLS.Certificates[0].Certificate.KeyFile.String())
}

func TestBuildCacheDecodesChangedFiles(t *testing.T) {
	configDir := t.TempDir()

	writeFile(t, filepath.Join(configDir, "a.yml"), `
http:
  routers:
    a:
      rule: Host(`+"`a.localhost`"+`)
      service: a
`)
	writeFile(t, filepath.Join(configDir, "b.yml"), `
http:
  routers:
    b:
      rule: Host(`+"`b.localhost`"+`)
      service: b
`)

	provider := newCachedProvider(t, configDir)

	first, err := provider.buildConfiguration()
	require.NoError(t, err)
	require.Contains(t, first.HTTP.Routers, "a")
	require.Contains(t, first.HTTP.Routers, "b")

	replaceFile(t, filepath.Join(configDir, "b.yml"), `
http:
  routers:
    b:
      rule: Host(`+"`b2.localhost`"+`)
      service: b
`)

	second, err := provider.buildConfiguration()
	require.NoError(t, err)
	assert.Equal(t, first.HTTP.Routers["a"], second.HTTP.Routers["a"])
	assert.Equal(t, "Host(`b2.localhost`)", second.HTTP.Routers["b"].Rule)

	require.NoError(t, os.Remove(filepath.Join(configDir, "b.yml")))

	third, err := provider.buildConfiguration()
	require.NoError(t, err)
	assert.Contains(t, third.HTTP.Routers, "a")
	assert.NotContains(t, third.HTTP.Routers, "b")
	assert.NotContains(t, provider.cache.configurations, filepath.Join(configDir, "b.yml"))
}

// TestBuildCacheIsNotModifiedByConsumers makes sure that a consumer modifying a configuration,
// as the configuration watcher does, does not change what the next build returns.
func TestBuildCacheIsNotModifiedByConsumers(t *testing.T) {
	configDir := t.TempDir()

	writeFile(t, filepath.Join(configDir, "a.yml"), `
http:
  routers:
    a:
      rule: Host(`+"`a.localhost`"+`)
      service: a
`)

	provider := newCachedProvider(t, configDir)

	first, err := provider.buildConfiguration()
	require.NoError(t, err)

	expected := first.DeepCopy()
	first.HTTP.Routers["a"].EntryPoints = []string{"web"}
	first.HTTP.Routers["injected"] = &dynamic.Router{}

	second, err := provider.buildConfiguration()
	require.NoError(t, err)
	assert.Equal(t, expected, second)
}

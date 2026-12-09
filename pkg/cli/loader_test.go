package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	paersercli "github.com/traefik/paerser/cli"
	"github.com/traefik/traefik/v3/cmd"
	"github.com/traefik/traefik/v3/pkg/cli"
)

func TestFileLoader_CrossProviderNamespaces(t *testing.T) {
	testCases := []struct {
		desc     string
		filename string
		content  string
		expected *[]string
	}{
		{
			desc:     "YAML unset",
			filename: "traefik.yml",
			content: `
providers:
  kubernetesCRD: {}
  kubernetesIngress: {}
  kubernetesGateway: {}
`,
			expected: nil,
		},
		{
			desc:     "YAML empty list",
			filename: "traefik.yml",
			content: `
providers:
  kubernetesCRD:
    crossProviderNamespaces: []
  kubernetesIngress:
    crossProviderNamespaces: []
  kubernetesGateway:
    crossProviderNamespaces: []
`,
			expected: &[]string{},
		},
		{
			desc:     "YAML list",
			filename: "traefik.yml",
			content: `
providers:
  kubernetesCRD:
    crossProviderNamespaces: [foo, bar]
  kubernetesIngress:
    crossProviderNamespaces: [foo, bar]
  kubernetesGateway:
    crossProviderNamespaces: [foo, bar]
`,
			expected: &[]string{"foo", "bar"},
		},
		{
			desc:     "TOML unset",
			filename: "traefik.toml",
			content: `
[providers.kubernetesCRD]
[providers.kubernetesIngress]
[providers.kubernetesGateway]
`,
			expected: nil,
		},
		{
			desc:     "TOML empty list",
			filename: "traefik.toml",
			content: `
[providers.kubernetesCRD]
  crossProviderNamespaces = []
[providers.kubernetesIngress]
  crossProviderNamespaces = []
[providers.kubernetesGateway]
  crossProviderNamespaces = []
`,
			expected: &[]string{},
		},
		{
			desc:     "TOML list",
			filename: "traefik.toml",
			content: `
[providers.kubernetesCRD]
  crossProviderNamespaces = ["foo", "bar"]
[providers.kubernetesIngress]
  crossProviderNamespaces = ["foo", "bar"]
[providers.kubernetesGateway]
  crossProviderNamespaces = ["foo", "bar"]
`,
			expected: &[]string{"foo", "bar"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), test.filename)
			require.NoError(t, os.WriteFile(path, []byte(test.content), 0o600))

			conf := cmd.NewTraefikConfiguration()
			loader := &cli.FileLoader{}
			ok, err := loader.Load([]string{"--configFile=" + path}, &paersercli.Command{Configuration: conf})
			require.NoError(t, err)
			require.False(t, ok)
			assert.Equal(t, path, loader.GetFilename())

			assertCrossProviderNamespaces(t, test.expected, conf)
		})
	}
}

func TestLoaders_PluginConfigurationFromFileFlagsAndEnvironment(t *testing.T) {
	const fileConfig = `
experimental:
  plugins:
    badger:
      moduleName: example.com/badger
      version: v1.0.0
`

	t.Run("flags complete the file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "traefik.yml")
		require.NoError(t, os.WriteFile(path, []byte(fileConfig), 0o600))

		conf := cmd.NewTraefikConfiguration()
		args := []string{
			"traefik",
			"--configFile=" + path,
			"--experimental.plugins.crowdsec.modulename=example.com/crowdsec",
			"--experimental.plugins.crowdsec.version=v3.0.0",
		}

		executeLoaders(t, conf, args)

		require.NotNil(t, conf.Experimental)
		require.Contains(t, conf.Experimental.Plugins, "badger")
		require.Contains(t, conf.Experimental.Plugins, "crowdsec")
		assert.Equal(t, "example.com/badger", conf.Experimental.Plugins["badger"].ModuleName)
		assert.Equal(t, "example.com/crowdsec", conf.Experimental.Plugins["crowdsec"].ModuleName)
		assert.Equal(t, "v3.0.0", conf.Experimental.Plugins["crowdsec"].Version)
	})

	t.Run("environment completes the file", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("HOME", dir)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "traefik.yml"), []byte(fileConfig), 0o600))

		t.Setenv("TRAEFIK_EXPERIMENTAL_PLUGINS_SABLIER_MODULENAME", "example.com/sablier")
		t.Setenv("TRAEFIK_EXPERIMENTAL_PLUGINS_SABLIER_VERSION", "v2.0.0")

		conf := cmd.NewTraefikConfiguration()

		executeLoaders(t, conf, []string{"traefik"})

		require.NotNil(t, conf.Experimental)
		require.Contains(t, conf.Experimental.Plugins, "badger")
		require.Contains(t, conf.Experimental.Plugins, "sablier")
		assert.Equal(t, "example.com/badger", conf.Experimental.Plugins["badger"].ModuleName)
		assert.Equal(t, "example.com/sablier", conf.Experimental.Plugins["sablier"].ModuleName)
	})
}

func executeLoaders(t *testing.T, conf *cmd.TraefikCmdConfiguration, args []string) {
	t.Helper()

	oldArgs := os.Args
	t.Cleanup(func() { os.Args = oldArgs })
	os.Args = args

	command := &paersercli.Command{
		Name:          "traefik",
		Configuration: conf,
		Resources:     []paersercli.ResourceLoader{&cli.FileLoader{}, &cli.FlagLoader{}, &cli.EnvLoader{}},
		Run:           func([]string) error { return nil },
	}
	require.NoError(t, paersercli.Execute(command))
}

func TestFlagLoader_CrossProviderNamespaces(t *testing.T) {
	testCases := []struct {
		desc     string
		args     []string
		expected *[]string
	}{
		{
			desc: "unset",
			args: []string{
				"--providers.kubernetescrd",
				"--providers.kubernetesingress",
				"--providers.kubernetesgateway",
			},
			expected: nil,
		},
		{
			desc: "empty list",
			args: []string{
				"--providers.kubernetescrd.crossprovidernamespaces=",
				"--providers.kubernetesingress.crossprovidernamespaces=",
				"--providers.kubernetesgateway.crossprovidernamespaces=",
			},
			expected: &[]string{},
		},
		{
			desc: "list",
			args: []string{
				"--providers.kubernetescrd.crossprovidernamespaces=foo,bar",
				"--providers.kubernetesingress.crossprovidernamespaces=foo,bar",
				"--providers.kubernetesgateway.crossprovidernamespaces=foo,bar",
			},
			expected: &[]string{"foo", "bar"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			conf := cmd.NewTraefikConfiguration()
			ok, err := (&cli.FlagLoader{}).Load(test.args, &paersercli.Command{Configuration: conf})
			require.NoError(t, err)
			require.True(t, ok)

			assertCrossProviderNamespaces(t, test.expected, conf)
		})
	}
}

func TestEnvLoader_CrossProviderNamespaces(t *testing.T) {
	testCases := []struct {
		desc     string
		env      map[string]string
		expected *[]string
	}{
		{
			desc: "unset",
			env: map[string]string{
				"TRAEFIK_PROVIDERS_KUBERNETESCRD":     "true",
				"TRAEFIK_PROVIDERS_KUBERNETESINGRESS": "true",
				"TRAEFIK_PROVIDERS_KUBERNETESGATEWAY": "true",
			},
			expected: nil,
		},
		{
			desc: "empty list",
			env: map[string]string{
				"TRAEFIK_PROVIDERS_KUBERNETESCRD_CROSSPROVIDERNAMESPACES":     "",
				"TRAEFIK_PROVIDERS_KUBERNETESINGRESS_CROSSPROVIDERNAMESPACES": "",
				"TRAEFIK_PROVIDERS_KUBERNETESGATEWAY_CROSSPROVIDERNAMESPACES": "",
			},
			expected: &[]string{},
		},
		{
			desc: "list",
			env: map[string]string{
				"TRAEFIK_PROVIDERS_KUBERNETESCRD_CROSSPROVIDERNAMESPACES":     "foo,bar",
				"TRAEFIK_PROVIDERS_KUBERNETESINGRESS_CROSSPROVIDERNAMESPACES": "foo,bar",
				"TRAEFIK_PROVIDERS_KUBERNETESGATEWAY_CROSSPROVIDERNAMESPACES": "foo,bar",
			},
			expected: &[]string{"foo", "bar"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			for key, value := range test.env {
				t.Setenv(key, value)
			}

			conf := cmd.NewTraefikConfiguration()
			ok, err := (&cli.EnvLoader{}).Load(nil, &paersercli.Command{Configuration: conf})
			require.NoError(t, err)
			require.True(t, ok)

			assertCrossProviderNamespaces(t, test.expected, conf)
		})
	}
}

func assertCrossProviderNamespaces(t *testing.T, expected *[]string, conf *cmd.TraefikCmdConfiguration) {
	t.Helper()

	require.NotNil(t, conf.Providers.KubernetesCRD)
	require.NotNil(t, conf.Providers.KubernetesIngress)
	require.NotNil(t, conf.Providers.KubernetesGateway)

	for _, actual := range []*[]string{
		conf.Providers.KubernetesCRD.CrossProviderNamespaces,
		conf.Providers.KubernetesIngress.CrossProviderNamespaces,
		conf.Providers.KubernetesGateway.CrossProviderNamespaces,
	} {
		if expected == nil {
			assert.Nil(t, actual)
			continue
		}

		require.NotNil(t, actual)
		assert.ElementsMatch(t, *expected, *actual)
	}
}

package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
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
			ok, err := (&cli.FileLoader{}).Load([]string{"--configFile=" + path}, &paersercli.Command{Configuration: conf})
			require.NoError(t, err)
			require.True(t, ok)

			assertCrossProviderNamespaces(t, test.expected, conf)
		})
	}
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

func TestFileLoader_WarnsOnIgnoredFlagsAndEnv(t *testing.T) {
	testCases := []struct {
		desc         string
		args         []string
		env          map[string]string
		expectWarn   bool
		warnContains []string
	}{
		{
			desc:       "config file only via --configFile, no warning",
			args:       []string{"--configFile=%s"},
			expectWarn: false,
		},
		{
			desc:       "config file only via --configfile (lowercase), no warning",
			args:       []string{"--configfile=%s"},
			expectWarn: false,
		},
		{
			desc:         "config file + extra CLI flag warns",
			args:         []string{"--configFile=%s", "--api=true"},
			expectWarn:   true,
			warnContains: []string{"--api"},
		},
		{
			desc:         "config file + extra CLI flag (lowercase) warns",
			args:         []string{"--configFile=%s", "--entrypoints.web.address=:80"},
			expectWarn:   true,
			warnContains: []string{"--entrypoints.web.address"},
		},
		{
			desc: "config file + TRAEFIK_ env var warns",
			args: []string{"--configFile=%s"},
			env: map[string]string{
				"TRAEFIK_API": "true",
			},
			expectWarn:   true,
			warnContains: []string{"TRAEFIK_API"},
		},
		{
			desc: "config file + TRAEFIK_CONFIGFILE env var only, no warning",
			args: []string{"--configFile=%s"},
			env: map[string]string{
				"TRAEFIK_CONFIGFILE": "/some/path",
			},
			expectWarn: false,
		},
		{
			desc: "config file + both extra flag and env var warns",
			args: []string{"--configFile=%s", "--api=true"},
			env: map[string]string{
				"TRAEFIK_LOG_LEVEL": "DEBUG",
			},
			expectWarn:   true,
			warnContains: []string{"--api", "TRAEFIK_LOG_LEVEL"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			// Write a minimal config file.
			path := filepath.Join(t.TempDir(), "traefik.yml")
			require.NoError(t, os.WriteFile(path, []byte("entryPoints:\n  web:\n    address: ':80'\n"), 0o600))

			// Build args, substituting the config file path.
			args := make([]string, len(test.args))
			for i, a := range test.args {
				args[i] = strings.ReplaceAll(a, "%s", path)
			}

			// Set environment variables.
			for k, v := range test.env {
				t.Setenv(k, v)
			}

			// Capture log output.
			var buf bytes.Buffer
			originalLogger := log.Logger
			log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
			originalLevel := zerolog.GlobalLevel()
			t.Cleanup(func() {
				log.Logger = originalLogger
				zerolog.SetGlobalLevel(originalLevel)
			})

			// As in the traefik command, the logs are hidden until the logger is set up.
			zerolog.SetGlobalLevel(zerolog.ErrorLevel)

			loader := &cli.FileLoader{}
			conf := cmd.NewTraefikConfiguration()
			ok, err := loader.Load(args, &paersercli.Command{Configuration: conf})
			require.NoError(t, err)
			require.True(t, ok)
			require.Empty(t, buf.String())

			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			loader.WarnIgnoredConfiguration()

			output := buf.String()
			if test.expectWarn {
				assert.Contains(t, output, "ignored", "expected a warning about ignored configuration")
				for _, sub := range test.warnContains {
					assert.Contains(t, output, sub, "expected warning to mention %s", sub)
				}
			} else {
				assert.NotContains(t, output, "ignored", "expected no warning about ignored configuration")
			}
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

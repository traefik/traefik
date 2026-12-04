package cli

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
	"github.com/traefik/paerser/cli"
	"github.com/traefik/traefik/v3/cmd"
)

func TestFileLoaderWarnsWhenOtherSourcesAreIgnored(t *testing.T) {
	configFile := filepath.Join(t.TempDir(), "traefik.yml")
	require.NoError(t, os.WriteFile(configFile, []byte("log:\n  level: DEBUG\n"), 0o600))

	testCases := []struct {
		desc        string
		args        []string
		env         map[string]string
		wantWarning bool
	}{
		{
			desc:        "flags are ignored",
			args:        []string{"--configfile=" + configFile, "--log.level=ERROR"},
			wantWarning: true,
		},
		{
			desc:        "environment variables are ignored",
			args:        []string{"--configfile=" + configFile},
			env:         map[string]string{"TRAEFIK_LOG_LEVEL": "ERROR"},
			wantWarning: true,
		},
		{
			desc:        "config file only",
			args:        []string{"--configfile=" + configFile},
			wantWarning: false,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			unsetTraefikEnv(t)

			for name, value := range test.env {
				t.Setenv(name, value)
			}

			var buf bytes.Buffer
			originalLogger := log.Logger
			log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
			t.Cleanup(func() { log.Logger = originalLogger })

			loader := &FileLoader{}
			loaded, err := loader.Load(test.args, &cli.Command{Configuration: cmd.NewTraefikConfiguration()})
			require.NoError(t, err)
			assert.True(t, loaded)

			if test.wantWarning {
				assert.Contains(t, buf.String(), "ignoring command-line flags and environment variables")
			} else {
				assert.NotContains(t, buf.String(), "ignoring command-line flags and environment variables")
			}
		})
	}
}

func unsetTraefikEnv(t *testing.T) {
	t.Helper()

	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(strings.ToUpper(name), "TRAEFIK_") {
			continue
		}

		// Register the original value for restoration by t.Setenv, then remove it
		// so that only the variables declared by the test are visible to the loader.
		t.Setenv(name, value)
		require.NoError(t, os.Unsetenv(name))
	}
}

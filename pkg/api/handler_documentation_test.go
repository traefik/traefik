package api

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/config/static"
)

var apiEndpointPlaceholder = regexp.MustCompile(`\{[^}]+\}`)

func normalizeAPIEndpoint(path string) string {
	return apiEndpointPlaceholder.ReplaceAllString(path, "{}")
}

func TestHandler_APIEndpointsDocumented(t *testing.T) {
	handler := New(static.Configuration{API: &static.API{}, Global: &static.Global{}}, &runtime.Configuration{})

	docs, err := os.ReadFile(filepath.Join("..", "..", "docs", "content", "reference", "install-configuration", "api-dashboard.md"))
	require.NoError(t, err)

	documented := make(map[string]struct{})
	for _, match := range regexp.MustCompile("`(/api/[^`]+)`").FindAllStringSubmatch(string(docs), -1) {
		documented[normalizeAPIEndpoint(match[1])] = struct{}{}
	}

	var missing []string
	err = handler.createRouter().Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		path, err := route.GetPathTemplate()
		if err != nil || !strings.HasPrefix(path, "/api/") {
			return nil
		}

		if _, ok := documented[normalizeAPIEndpoint(path)]; !ok {
			missing = append(missing, path)
		}

		return nil
	})
	require.NoError(t, err)

	slices.Sort(missing)
	assert.Empty(t, missing)
}

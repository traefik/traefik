package consulcatalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDocumentationLoadBalancerStrategy(t *testing.T) {
	path := filepath.Join("..", "..", "..", "docs", "content", "reference", "routing-configuration", "other-providers", "consul-catalog.md")
	content, err := os.ReadFile(path)
	require.NoError(t, err)

	var strategyLine string
	for _, line := range strings.Split(string(content), "\n") {
		if strings.Contains(line, "`traefik.http.services.<service_name>.loadbalancer.strategy`") {
			strategyLine = line
			break
		}
	}

	require.NotEmpty(t, strategyLine)
	assert.Contains(t, strategyLine, "../http/load-balancing/service.md#load-balancing-strategies")
	assert.Contains(t, strategyLine, "| `wrr` |")
}

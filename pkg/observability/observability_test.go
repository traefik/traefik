package observability

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/version"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

func TestNewOTelResource(t *testing.T) {
	res, err := NewOTelResource(context.Background(), "traefik", map[string]string{"foo": "bar", "host.name": "custom"})
	require.NoError(t, err)

	attrs := res.Attributes()
	assert.Contains(t, attrs, semconv.ServiceName("traefik"))
	assert.Contains(t, attrs, semconv.ServiceVersion(version.Version))
	assert.Contains(t, attrs, attribute.String("foo", "bar"))
	assert.Contains(t, res.Attributes(), semconv.HostName("custom"))
}

func TestNewOTelResource_envOverridesAttributes(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "service.name=from-env,foo=from-env")

	res, err := NewOTelResource(context.Background(), "traefik", map[string]string{"foo": "bar"})
	require.NoError(t, err)

	attrs := res.Attributes()
	assert.Contains(t, attrs, semconv.ServiceName("from-env"))
	assert.Contains(t, attrs, attribute.String("foo", "from-env"))
}

func TestValidUTF8(t *testing.T) {
	tests := []struct {
		desc     string
		value    string
		expected string
	}{
		{
			desc:     "single invalid byte",
			value:    "\xff",
			expected: "\uFFFD",
		},
		{
			desc:     "truncated multi-byte sequence",
			value:    "a\xe2\x82",
			expected: "a\uFFFD",
		},
		{
			desc:     "lone continuation byte",
			value:    "a\x80b",
			expected: "a\uFFFDb",
		},
		{
			desc:     "consecutive invalid bytes are replaced once",
			value:    "a\xff\xfe\xfdb",
			expected: "a\uFFFDb",
		},
		{
			desc:     "separate invalid bytes",
			value:    "a\xffb\xffc",
			expected: "a\uFFFDb\uFFFDc",
		},
		{
			desc:     "invalid byte at the start",
			value:    "\xffabc",
			expected: "\uFFFDabc",
		},
		{
			desc:     "invalid byte at the end",
			value:    "abc\xff",
			expected: "abc\uFFFD",
		},
		{
			desc:     "invalid byte next to a valid multi-byte character",
			value:    "é\xff世",
			expected: "é\uFFFD世",
		},
	}

	for _, test := range tests {
		t.Run(test.desc, func(t *testing.T) {
			assert.Equal(t, test.expected, ValidUTF8(test.value))
		})
	}
}

func TestValidUTF8_validIsNotReallocated(t *testing.T) {
	tests := []struct {
		desc  string
		value string
	}{
		{
			desc:  "empty",
			value: "",
		},
		{
			desc:  "ASCII",
			value: "www.example.com:8080",
		},
		{
			desc:  "multi-byte",
			value: "/é/世界/🙂",
		},
		{
			desc:  "replacement character",
			value: "a\uFFFDb",
		},
	}

	for _, test := range tests {
		t.Run(test.desc, func(t *testing.T) {
			var got string
			allocs := testing.AllocsPerRun(100, func() {
				got = ValidUTF8(test.value)
			})

			assert.Equal(t, test.value, got)
			assert.Zero(t, allocs)
		})
	}
}

func BenchmarkValidUTF8(b *testing.B) {
	benchmarks := []struct {
		desc  string
		value string
	}{
		{
			desc:  "valid method",
			value: "GET",
		},
		{
			desc:  "valid host",
			value: "www.example.com:8080",
		},
		{
			desc:  "valid user agent",
			value: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36",
		},
		{
			desc:  "invalid host",
			value: "www.example\xff.com:8080",
		},
	}

	for _, benchmark := range benchmarks {
		b.Run(benchmark.desc, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				ValidUTF8(benchmark.value)
			}
		})
	}
}

package acme

import (
	"testing"

	"github.com/go-acme/lego/v5/certcrypto"
	"github.com/stretchr/testify/assert"
)

func TestGetKeyType(t *testing.T) {
	testCases := []struct {
		desc     string
		value    string
		expected certcrypto.KeyType
	}{
		{
			desc:     "EC256",
			value:    "EC256",
			expected: certcrypto.EC256,
		},
		{
			desc:     "EC384",
			value:    "EC384",
			expected: certcrypto.EC384,
		},
		{
			desc:     "RSA2048",
			value:    "RSA2048",
			expected: certcrypto.RSA2048,
		},
		{
			desc:     "RSA4096",
			value:    "RSA4096",
			expected: certcrypto.RSA4096,
		},
		{
			desc:     "RSA8192",
			value:    "RSA8192",
			expected: certcrypto.RSA8192,
		},
		{
			desc:     "MLDSA44",
			value:    "MLDSA44",
			expected: certcrypto.MLDSA44,
		},
		{
			desc:     "MLDSA65",
			value:    "MLDSA65",
			expected: certcrypto.MLDSA65,
		},
		{
			desc:     "MLDSA87",
			value:    "MLDSA87",
			expected: certcrypto.MLDSA87,
		},
		{
			desc:     "empty value falls back on RSA4096",
			value:    "",
			expected: certcrypto.RSA4096,
		},
		{
			desc:     "unknown value falls back on RSA4096",
			value:    "MLDSA",
			expected: certcrypto.RSA4096,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.expected, GetKeyType(t.Context(), test.value))
		})
	}
}

package types

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewHTTPCodeRanges(t *testing.T) {
	testCases := []struct {
		desc     string
		blocks   []string
		expected HTTPCodeRanges
		wantErr  bool
	}{
		{
			desc:     "single code",
			blocks:   []string{"500"},
			expected: HTTPCodeRanges{{500, 500}},
		},
		{
			desc:     "range",
			blocks:   []string{"500-502"},
			expected: HTTPCodeRanges{{500, 502}},
		},
		{
			desc:     "multiple blocks",
			blocks:   []string{"404", "500-502"},
			expected: HTTPCodeRanges{{404, 404}, {500, 502}},
		},
		{
			desc:    "reversed range",
			blocks:  []string{"502-500"},
			wantErr: true,
		},
		{
			desc:    "too many parts",
			blocks:  []string{"500-502-504"},
			wantErr: true,
		},
		{
			desc:    "not a number",
			blocks:  []string{"foo"},
			wantErr: true,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			ranges, err := NewHTTPCodeRanges(test.blocks)
			if test.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.expected, ranges)
		})
	}
}

func TestHTTPCodeRangesContains(t *testing.T) {
	ranges, err := NewHTTPCodeRanges([]string{"404", "500-502"})
	require.NoError(t, err)

	assert.True(t, ranges.Contains(404))
	assert.True(t, ranges.Contains(500))
	assert.True(t, ranges.Contains(502))
	assert.False(t, ranges.Contains(403))
	assert.False(t, ranges.Contains(503))
}

package api

import (
	"math"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPagination(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                   string
		page, perPage, maximum int
		want                   pageInfo
		wantErr                bool
	}{
		{name: "overflowing offset", page: math.MaxInt, perPage: 2, maximum: 2, wantErr: true},
		{name: "overflowing end", page: 2, perPage: math.MaxInt - 1, maximum: math.MaxInt,
			want: pageInfo{startIndex: math.MaxInt - 1, endIndex: math.MaxInt, nextPage: 1}},
		{name: "another page", page: 1, perPage: 2, maximum: 3, want: pageInfo{endIndex: 2, nextPage: 2}},
		{name: "empty first page", page: 1, perPage: 2, maximum: 0, want: pageInfo{nextPage: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			url := "/api/http/routers?per_page=" + strconv.Itoa(tc.perPage) + "&page=" + strconv.Itoa(tc.page)
			info, err := pagination(httptest.NewRequest("GET", url, nil), tc.maximum)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, info)
		})
	}
}

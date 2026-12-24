package accesslog

import (
	"net/http"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommonLogFormatter_Format(t *testing.T) {
	clf := CommonLogFormatter{}

	testCases := []struct {
		name        string
		data        map[string]any
		expectedLog string
	}{
		{
			name: "DownstreamStatus & DownstreamContentSize are nil",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               123 * time.Second,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "Client",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/foo",
				RequestProtocol:        "http",
				DownstreamStatus:       nil,
				DownstreamContentSize:  nil,
				RequestRefererHeader:   "",
				RequestUserAgentHeader: "",
				RequestCount:           0,
				RouterName:             "",
				ServiceURL:             "",
			},
			expectedLog: `10.0.0.1 - Client [10/Nov/2009:23:00:00 +0000] "GET /foo http" - - "-" "-" 0 "-" "-" 123000ms
`,
		},
		{
			name: "all data",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               123 * time.Second,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "Client",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/foo",
				RequestProtocol:        "http",
				DownstreamStatus:       123,
				DownstreamContentSize:  132,
				RequestRefererHeader:   "referer",
				RequestUserAgentHeader: "agent",
				RequestCount:           nil,
				RouterName:             "foo",
				ServiceURL:             "http://10.0.0.2/toto",
			},
			expectedLog: `10.0.0.1 - Client [10/Nov/2009:23:00:00 +0000] "GET /foo http" 123 132 "referer" "agent" - "foo" "http://10.0.0.2/toto" 123000ms
`,
		},
		{
			name: "all data with local time",
			data: map[string]any{
				StartLocal:             time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               123 * time.Second,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "Client",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/foo",
				RequestProtocol:        "http",
				DownstreamStatus:       123,
				DownstreamContentSize:  132,
				RequestRefererHeader:   "referer",
				RequestUserAgentHeader: "agent",
				RequestCount:           nil,
				RouterName:             "foo",
				ServiceURL:             "http://10.0.0.2/toto",
			},
			expectedLog: `10.0.0.1 - Client [10/Nov/2009:14:00:00 -0900] "GET /foo http" 123 132 "referer" "agent" - "foo" "http://10.0.0.2/toto" 123000ms
`,
		},
		{
			name: "user-agent with double quote is escaped",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               1 * time.Millisecond,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "-",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/",
				RequestProtocol:        "HTTP/1.1",
				DownstreamStatus:       200,
				DownstreamContentSize:  0,
				RequestRefererHeader:   "-",
				RequestUserAgentHeader: `foo " bar`,
				RequestCount:           1,
				RouterName:             "test@file",
				ServiceURL:             "http://127.0.0.1:8080",
			},
			expectedLog: `10.0.0.1 - - [10/Nov/2009:23:00:00 +0000] "GET / HTTP/1.1" 200 0 "-" "foo \" bar" 1 "test@file" "http://127.0.0.1:8080" 1ms
`,
		},
		{
			name: "username with line feed is escaped",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               1 * time.Millisecond,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "alice\nbob",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/",
				RequestProtocol:        "HTTP/1.1",
				DownstreamStatus:       200,
				DownstreamContentSize:  0,
				RequestRefererHeader:   "-",
				RequestUserAgentHeader: "-",
				RequestCount:           1,
				RouterName:             "test@file",
				ServiceURL:             "http://127.0.0.1:8080",
			},
			expectedLog: `10.0.0.1 - alice\x0abob [10/Nov/2009:23:00:00 +0000] "GET / HTTP/1.1" 200 0 "-" "-" 1 "test@file" "http://127.0.0.1:8080" 1ms
`,
		},
		{
			name: "method and path with double quote are escaped",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               1 * time.Millisecond,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "-",
				RequestMethod:          `G"ET`,
				RequestPath:            `/foo?bar="baz"`,
				RequestProtocol:        "HTTP/1.1",
				DownstreamStatus:       200,
				DownstreamContentSize:  0,
				RequestRefererHeader:   "-",
				RequestUserAgentHeader: "-",
				RequestCount:           1,
				RouterName:             "test@file",
				ServiceURL:             "http://127.0.0.1:8080",
			},
			expectedLog: `10.0.0.1 - - [10/Nov/2009:23:00:00 +0000] "G\"ET /foo?bar=\"baz\" HTTP/1.1" 200 0 "-" "-" 1 "test@file" "http://127.0.0.1:8080" 1ms
`,
		},
		{
			name: "referer and user-agent with backslash are escaped",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               1 * time.Millisecond,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "-",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/",
				RequestProtocol:        "HTTP/1.1",
				DownstreamStatus:       200,
				DownstreamContentSize:  0,
				RequestRefererHeader:   `foo\`,
				RequestUserAgentHeader: `foo \" bar`,
				RequestCount:           1,
				RouterName:             "test@file",
				ServiceURL:             "http://127.0.0.1:8080",
			},
			expectedLog: `10.0.0.1 - - [10/Nov/2009:23:00:00 +0000] "GET / HTTP/1.1" 200 0 "foo\\" "foo \\\" bar" 1 "test@file" "http://127.0.0.1:8080" 1ms
`,
		},
	}

	var err error
	time.Local, err = time.LoadLocation("Etc/GMT+9")
	require.NoError(t, err)

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			entry := &logrus.Entry{Data: test.data}

			raw, err := clf.Format(entry)
			assert.NoError(t, err)

			assert.Equal(t, test.expectedLog, string(raw))
		})
	}
}

func TestGenericCLFLogFormatter_Format(t *testing.T) {
	clf := GenericCLFLogFormatter{}

	testCases := []struct {
		name        string
		data        map[string]any
		expectedLog string
	}{
		{
			name: "DownstreamStatus & DownstreamContentSize are nil",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               123 * time.Second,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "Client",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/foo",
				RequestProtocol:        "http",
				DownstreamStatus:       nil,
				DownstreamContentSize:  nil,
				RequestRefererHeader:   "",
				RequestUserAgentHeader: "",
				RequestCount:           0,
				RouterName:             "",
				ServiceURL:             "",
			},
			expectedLog: `10.0.0.1 - Client [10/Nov/2009:23:00:00 +0000] "GET /foo http" - - "-" "-"
`,
		},
		{
			name: "all data",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               123 * time.Second,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "Client",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/foo",
				RequestProtocol:        "http",
				DownstreamStatus:       123,
				DownstreamContentSize:  132,
				RequestRefererHeader:   "referer",
				RequestUserAgentHeader: "agent",
				RequestCount:           nil,
				RouterName:             "foo",
				ServiceURL:             "http://10.0.0.2/toto",
			},
			expectedLog: `10.0.0.1 - Client [10/Nov/2009:23:00:00 +0000] "GET /foo http" 123 132 "referer" "agent"
`,
		},
		{
			name: "all data with local time",
			data: map[string]any{
				StartLocal:             time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               123 * time.Second,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "Client",
				RequestMethod:          http.MethodGet,
				RequestPath:            "/foo",
				RequestProtocol:        "http",
				DownstreamStatus:       123,
				DownstreamContentSize:  132,
				RequestRefererHeader:   "referer",
				RequestUserAgentHeader: "agent",
				RequestCount:           nil,
				RouterName:             "foo",
				ServiceURL:             "http://10.0.0.2/toto",
			},
			expectedLog: `10.0.0.1 - Client [10/Nov/2009:14:00:00 -0900] "GET /foo http" 123 132 "referer" "agent"
`,
		},
		{
			name: "special characters are escaped",
			data: map[string]any{
				StartUTC:               time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC),
				Duration:               1 * time.Millisecond,
				ClientHost:             "10.0.0.1",
				ClientUsername:         "alice\nbob",
				RequestMethod:          `G"ET`,
				RequestPath:            `/foo?bar="baz"`,
				RequestProtocol:        "HTTP/1.1",
				DownstreamStatus:       200,
				DownstreamContentSize:  0,
				RequestRefererHeader:   `foo\`,
				RequestUserAgentHeader: `foo \" bar`,
				RequestCount:           1,
				RouterName:             "test@file",
				ServiceURL:             "http://127.0.0.1:8080",
			},
			expectedLog: `10.0.0.1 - alice\x0abob [10/Nov/2009:23:00:00 +0000] "G\"ET /foo?bar=\"baz\" HTTP/1.1" 200 0 "foo\\" "foo \\\" bar"
`,
		},
	}

	var err error
	time.Local, err = time.LoadLocation("Etc/GMT+9")
	require.NoError(t, err)

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			entry := &logrus.Entry{Data: test.data}

			raw, err := clf.Format(entry)
			assert.NoError(t, err)

			assert.Equal(t, test.expectedLog, string(raw))
		})
	}
}

func Test_toLog(t *testing.T) {
	testCases := []struct {
		desc         string
		fields       logrus.Fields
		fieldName    string
		defaultValue string
		quoted       bool
		expectedLog  any
	}{
		{
			desc: "Should return int 1",
			fields: logrus.Fields{
				"Powpow": 1,
			},
			fieldName:    "Powpow",
			defaultValue: defaultValue,
			quoted:       false,
			expectedLog:  1,
		},
		{
			desc: "Should return string foo",
			fields: logrus.Fields{
				"Powpow": "foo",
			},
			fieldName:    "Powpow",
			defaultValue: defaultValue,
			quoted:       true,
			expectedLog:  `"foo"`,
		},
		{
			desc: "Should escape double quotes in quoted string",
			fields: logrus.Fields{
				"Powpow": `foo " bar`,
			},
			fieldName:    "Powpow",
			defaultValue: defaultValue,
			quoted:       true,
			expectedLog:  `"foo \" bar"`,
		},
		{
			desc: "Should escape double quotes in unquoted string",
			fields: logrus.Fields{
				"Powpow": `foo " bar`,
			},
			fieldName:    "Powpow",
			defaultValue: defaultValue,
			quoted:       false,
			expectedLog:  `foo \" bar`,
		},
		{
			desc: "Should escape backslashes",
			fields: logrus.Fields{
				"Powpow": `foo \ bar`,
			},
			fieldName:    "Powpow",
			defaultValue: defaultValue,
			quoted:       true,
			expectedLog:  `"foo \\ bar"`,
		},
		{
			desc: "Should escape control characters",
			fields: logrus.Fields{
				"Powpow": "foo\r\n\tbar\x00\x7f",
			},
			fieldName:    "Powpow",
			defaultValue: defaultValue,
			quoted:       false,
			expectedLog:  `foo\x0d\x0a\x09bar\x00\x7f`,
		},
		{
			desc: "Should not escape non-ASCII characters",
			fields: logrus.Fields{
				"Powpow": "föö \u00a0 bär",
			},
			fieldName:    "Powpow",
			defaultValue: defaultValue,
			quoted:       true,
			expectedLog:  "\"föö \u00a0 bär\"",
		},
		{
			desc: "Should return defaultValue if fieldName does not exist",
			fields: logrus.Fields{
				"Powpow": "foo",
			},
			fieldName:    "",
			defaultValue: defaultValue,
			quoted:       false,
			expectedLog:  "-",
		},
		{
			desc:         "Should return defaultValue if fields is nil",
			fields:       nil,
			fieldName:    "",
			defaultValue: defaultValue,
			quoted:       false,
			expectedLog:  "-",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			lg := toLog(test.fields, test.fieldName, defaultValue, test.quoted)

			assert.Equal(t, test.expectedLog, lg)
		})
	}
}

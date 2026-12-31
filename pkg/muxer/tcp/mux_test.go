package tcp

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/tcp"
)

func Test_addTCPRoute(t *testing.T) {
	testCases := []struct {
		desc       string
		rule       string
		serverName string
		remoteAddr string
		protos     []string
		routeErr   bool
		matchErr   bool
	}{
		{
			desc:     "no tree",
			routeErr: true,
		},
		{
			desc:     "Rule with no matcher",
			rule:     "rulewithnotmatcher",
			routeErr: true,
		},
		{
			desc:       "Empty HostSNI rule",
			rule:       "HostSNI(``)",
			serverName: "example.org",
			routeErr:   true,
		},
		{
			desc:       "Valid HostSNI rule matching",
			rule:       "HostSNI(`example.org`)",
			serverName: "example.org",
		},
		{
			desc:       "Valid negative HostSNI rule matching",
			rule:       "!HostSNI(`example.com`)",
			serverName: "example.org",
		},
		{
			desc:       "Valid HostSNI rule matching with alternative case",
			rule:       "hostsni(`example.org`)",
			serverName: "example.org",
		},
		{
			desc:       "Valid HostSNI rule matching with alternative case",
			rule:       "HOSTSNI(`example.org`)",
			serverName: "example.org",
		},
		{
			desc:       "Valid HostSNI rule not matching",
			rule:       "HostSNI(`example.org`)",
			serverName: "example.com",
			matchErr:   true,
		},
		{
			desc:       "Valid negative HostSNI rule not matching",
			rule:       "!HostSNI(`example.com`)",
			serverName: "example.com",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI and ClientIP rule matching",
			rule:       "HostSNI(`example.org`) && ClientIP(`10.0.0.1`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid negative HostSNI and ClientIP rule matching",
			rule:       "!HostSNI(`example.com`) && ClientIP(`10.0.0.1`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid HostSNI and negative ClientIP rule matching",
			rule:       "HostSNI(`example.org`) && !ClientIP(`10.0.0.2`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid negative HostSNI and negative ClientIP rule matching",
			rule:       "!HostSNI(`example.com`) && !ClientIP(`10.0.0.2`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid negative HostSNI or negative ClientIP rule matching",
			rule:       "!(HostSNI(`example.com`) || ClientIP(`10.0.0.2`))",
			serverName: "example.org",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid negative HostSNI and negative ClientIP rule matching",
			rule:       "!(HostSNI(`example.com`) && ClientIP(`10.0.0.2`))",
			serverName: "example.org",
			remoteAddr: "10.0.0.2:80",
		},
		{
			desc:       "Valid negative HostSNI and negative ClientIP rule matching",
			rule:       "!(HostSNI(`example.com`) && ClientIP(`10.0.0.2`))",
			serverName: "example.com",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid negative HostSNI and negative ClientIP rule matching",
			rule:       "!(HostSNI(`example.com`) && ClientIP(`10.0.0.2`))",
			serverName: "example.com",
			remoteAddr: "10.0.0.2:80",
			matchErr:   true,
		},
		{
			desc:       "Valid negative HostSNI and negative ClientIP rule matching",
			rule:       "!(HostSNI(`example.com`) && ClientIP(`10.0.0.2`))",
			serverName: "example.org",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid HostSNI and ClientIP rule not matching",
			rule:       "HostSNI(`example.org`) && ClientIP(`10.0.0.1`)",
			serverName: "example.com",
			remoteAddr: "10.0.0.1:80",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI and ClientIP rule not matching",
			rule:       "HostSNI(`example.org`) && ClientIP(`10.0.0.1`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.2:80",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI or ClientIP rule matching",
			rule:       "HostSNI(`example.org`) || ClientIP(`10.0.0.1`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid HostSNI or ClientIP rule matching",
			rule:       "HostSNI(`example.org`) || ClientIP(`10.0.0.1`)",
			serverName: "example.com",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid HostSNI or ClientIP rule matching",
			rule:       "HostSNI(`example.org`) || ClientIP(`10.0.0.1`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.2:80",
		},
		{
			desc:       "Valid HostSNI or ClientIP rule not matching",
			rule:       "HostSNI(`example.org`) || ClientIP(`10.0.0.1`)",
			serverName: "example.com",
			remoteAddr: "10.0.0.2:80",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI x 3 OR rule matching",
			rule:       "HostSNI(`example.org`) || HostSNI(`example.eu`) || HostSNI(`example.com`)",
			serverName: "example.org",
		},
		{
			desc:       "Valid HostSNI x 3 OR rule not matching",
			rule:       "HostSNI(`example.org`) || HostSNI(`example.eu`) || HostSNI(`example.com`)",
			serverName: "baz",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI and ClientIP Combined rule matching",
			rule:       "HostSNI(`example.org`) || HostSNI(`example.com`) && ClientIP(`10.0.0.1`)",
			serverName: "example.org",
			remoteAddr: "10.0.0.2:80",
		},
		{
			desc:       "Valid HostSNI and ClientIP Combined rule matching",
			rule:       "HostSNI(`example.org`) || HostSNI(`example.com`) && ClientIP(`10.0.0.1`)",
			serverName: "example.com",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid HostSNI and ClientIP Combined rule not matching",
			rule:       "HostSNI(`example.org`) || HostSNI(`example.com`) && ClientIP(`10.0.0.1`)",
			serverName: "example.com",
			remoteAddr: "10.0.0.2:80",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI and ClientIP Combined rule not matching",
			rule:       "HostSNI(`example.org`) || HostSNI(`example.com`) && ClientIP(`10.0.0.1`)",
			serverName: "baz",
			remoteAddr: "10.0.0.1:80",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI and ClientIP complex combined rule matching",
			rule:       "(HostSNI(`example.org`) || HostSNI(`example.com`)) && (ClientIP(`10.0.0.1`) || ClientIP(`10.0.0.2`))",
			serverName: "example.com",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid HostSNI and ClientIP complex combined rule not matching",
			rule:       "(HostSNI(`example.org`) || HostSNI(`example.com`)) && (ClientIP(`10.0.0.1`) || ClientIP(`10.0.0.2`))",
			serverName: "baz",
			remoteAddr: "10.0.0.1:80",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI and ClientIP complex combined rule not matching",
			rule:       "(HostSNI(`example.org`) || HostSNI(`example.com`)) && (ClientIP(`10.0.0.1`) || ClientIP(`10.0.0.2`))",
			serverName: "example.com",
			remoteAddr: "10.0.0.3:80",
			matchErr:   true,
		},
		{
			desc:       "Valid HostSNI and ClientIP more complex (but absurd) combined rule matching",
			rule:       "(HostSNI(`example.org`) || (HostSNI(`example.com`) && !HostSNI(`example.org`))) && ((ClientIP(`10.0.0.1`) && !ClientIP(`10.0.0.2`)) || ClientIP(`10.0.0.2`)) ",
			serverName: "example.com",
			remoteAddr: "10.0.0.1:80",
		},
		{
			desc:       "Valid complex alternative case ALPN and HostSNI rule",
			rule:       "ALPN(`h2c`) && (!ALPN(`h2`) || HostSNI(`example.eu`))",
			protos:     []string{"h2c", "mqtt"},
			serverName: "example.eu",
		},
		{
			desc:       "Valid complex alternative case ALPN and HostSNI rule not matching by SNI",
			rule:       "ALPN(`h2c`) && (!ALPN(`h2`) || HostSNI(`example.eu`))",
			protos:     []string{"h2c", "http/1.1", "h2"},
			serverName: "example.com",
			matchErr:   true,
		},
		{
			desc:       "Valid complex alternative case ALPN and HostSNI rule matching by ALPN",
			rule:       "ALPN(`h2c`) && (!ALPN(`h2`) || HostSNI(`example.eu`))",
			protos:     []string{"h2c", "http/1.1"},
			serverName: "example.com",
		},
		{
			desc:       "Valid complex alternative case ALPN and HostSNI rule not matching by protos",
			rule:       "ALPN(`h2c`) && (!ALPN(`h2`) || HostSNI(`example.eu`))",
			protos:     []string{"http/1.1", "mqtt"},
			serverName: "example.com",
			matchErr:   true,
		},
		{
			desc:       "Matching IPv4",
			rule:       "HostSNI(`127.0.0.1`)",
			serverName: "127.0.0.1",
		},
		{
			desc:       "Matching IPv6",
			rule:       "HostSNI(`10::10`)",
			serverName: "10::10",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			msg := "BYTES"
			handler := tcp.HandlerFunc(func(conn tcp.WriteCloser) {
				_, err := conn.Write([]byte(msg))
				require.NoError(t, err)
			})

			router, err := NewMuxer(nil)
			require.NoError(t, err)

			err = router.AddRoute(test.rule, "", 0, "", handler)
			if test.routeErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			addr := "0.0.0.0:0"
			if test.remoteAddr != "" {
				addr = test.remoteAddr
			}

			conn := &fakeConn{
				call:       map[string]int{},
				remoteAddr: fakeAddr{addr: addr},
			}

			connData, err := NewConnData(test.serverName, conn.RemoteAddr(), test.protos)
			require.NoError(t, err)

			matchingHandler, _ := router.Match(connData)
			if test.matchErr {
				require.Nil(t, matchingHandler)
				return
			}

			require.NotNil(t, matchingHandler)

			matchingHandler.ServeTCP(conn)

			n, ok := conn.call[msg]
			assert.Equal(t, 1, n)
			assert.True(t, ok)
		})
	}
}

func TestParseHostSNI(t *testing.T) {
	testCases := []struct {
		desc          string
		expression    string
		domain        []string
		errorExpected bool
	}{
		{
			desc:          "Unknown rule",
			expression:    "Unknown(`example.com`)",
			errorExpected: true,
		},
		{
			desc:       "HostSNI rule",
			expression: "HostSNI(`example.com`)",
			domain:     []string{"example.com"},
		},
		{
			desc:       "HostSNI rule upper",
			expression: "HOSTSNI(`example.com`)",
			domain:     []string{"example.com"},
		},
		{
			desc:       "HostSNI rule lower",
			expression: "hostsni(`example.com`)",
			domain:     []string{"example.com"},
		},
		{
			desc:       "HostSNI IPv4",
			expression: "HostSNI(`127.0.0.1`)",
			domain:     []string{"127.0.0.1"},
		},
		{
			desc:       "HostSNI IPv6",
			expression: "HostSNI(`10::10`)",
			domain:     []string{"10::10"},
		},
		{
			desc:       "No hostSNI rule",
			expression: "ClientIP(`10.1`)",
		},
		{
			desc:       "HostSNI rule and another rule",
			expression: "HostSNI(`example.com`) && ClientIP(`10.1`)",
			domain:     []string{"example.com"},
		},
		{
			desc:       "HostSNI rule to lower and another rule",
			expression: "HostSNI(`example.com`) && ClientIP(`10.1`)",
			domain:     []string{"example.com"},
		},
		{
			desc:       "HostSNI rule with no domain",
			expression: "HostSNI() && ClientIP(`10.1`)",
		},
		{
			desc:       "Negated HostSNI rule",
			expression: "!HostSNI(`example.com`)",
		},
		{
			desc:       "HostSNI rule and negated HostSNI rule",
			expression: "HostSNI(`example.com`) && !HostSNI(`example.org`)",
			domain:     []string{"example.com"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			domains, err := ParseHostSNI(test.expression)

			if test.errorExpected {
				require.Errorf(t, err, "unable to parse correctly the domains in the HostSNI rule from %q", test.expression)
			} else {
				require.NoError(t, err, "%s: Error while parsing domain.", test.expression)
			}

			assert.Equal(t, test.domain, domains, "%s: Error parsing domains from expression.", test.expression)
		})
	}
}

func Test_Priority(t *testing.T) {
	type rule struct {
		rule     string
		priority int
		provider string
	}

	testCases := []struct {
		desc             string
		rules            []rule
		serverName       string
		expectedRule     string
		expectedProvider string
	}{
		{
			desc: "One matching rule, same priority",
			rules: []rule{
				{rule: "HostSNI(`example.com`)"},
				{rule: "HostSNI(`example.org`)"},
			},
			serverName:   "example.com",
			expectedRule: "HostSNI(`example.com`)",
		},
		{
			desc: "One matching rule, custom priority",
			rules: []rule{
				{rule: "HostSNI(`example.com`)", priority: 10000},
				{rule: "HostSNI(`example.org`)"},
			},
			serverName:   "example.org",
			expectedRule: "HostSNI(`example.org`)",
		},
		{
			desc: "Same rule and priority, kubernetescrd wins over kubernetes",
			rules: []rule{
				{rule: "HostSNI(`example.org`)", provider: "kubernetescrd"},
				{rule: "HostSNI(`example.org`)", provider: "kubernetes"},
			},
			serverName:       "example.org",
			expectedRule:     "HostSNI(`example.org`)",
			expectedProvider: "kubernetescrd",
		},
		{
			desc: "Same rule and priority, known provider wins over unknown provider",
			rules: []rule{
				{rule: "HostSNI(`example.org`)", provider: "kubernetescrd"},
				{rule: "HostSNI(`example.org`)", provider: "foo"},
			},
			serverName:       "example.org",
			expectedRule:     "HostSNI(`example.org`)",
			expectedProvider: "kubernetescrd",
		},
		{
			desc: "Same rule, higher numeric priority wins regardless of provider",
			rules: []rule{
				{rule: "HostSNI(`example.org`)", priority: 10, provider: "kubernetescrd"},
				{rule: "HostSNI(`example.org`)", priority: 20, provider: "kubernetes"},
			},
			serverName:       "example.org",
			expectedRule:     "HostSNI(`example.org`)",
			expectedProvider: "kubernetes",
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			muxer, err := NewMuxer([]string{"kubernetescrd", "kubernetes"})
			require.NoError(t, err)

			var (
				matchedRule     string
				matchedProvider string
			)
			for _, r := range test.rules {
				err := muxer.AddRoute(r.rule, "", r.priority, r.provider, tcp.HandlerFunc(func(conn tcp.WriteCloser) {
					matchedRule = r.rule
					matchedProvider = r.provider
				}))
				require.NoError(t, err)
			}

			handler, _ := muxer.Match(ConnData{
				serverName: test.serverName,
			})
			require.NotNil(t, handler)

			handler.ServeTCP(nil)
			assert.Equal(t, test.expectedRule, matchedRule)
			assert.Equal(t, test.expectedProvider, matchedProvider)
		})
	}
}

func TestGetRulePriority(t *testing.T) {
	testCases := []struct {
		desc     string
		rule     string
		expected int
	}{
		{
			desc:     "simple rule",
			rule:     "HostSNI(`example.org`)",
			expected: 22,
		},
		{
			desc:     "HostSNI(`*`) rule",
			rule:     "HostSNI(`*`)",
			expected: -1,
		},
		{
			desc:     "strange HostSNI(`*`) rule",
			rule:     "   HostSNI ( `*` )       ",
			expected: -1,
		},
		{
			desc:     "subdomain rule",
			rule:     "HostSNI(`a.example.org`)",
			expected: 24,
		},
		{
			desc:     "wildcard rule",
			rule:     "HostSNI(`*.example.org`)",
			expected: 24,
		},
		{
			desc:     "double wildcard rule",
			rule:     "HostSNI(`**.example.org`)",
			expected: 23,
		},
		{
			desc:     "negated double wildcard rule",
			rule:     "HostSNI(`example.org`) && !HostSNI(`**.example.org`)",
			expected: 52,
		},
		{
			desc:     "double wildcard rule with another matcher",
			rule:     "HostSNI(`**.example.org`) && ALPN(`h2`)",
			expected: 37,
		},
		{
			desc:     "HostSNI(`*`) rule with another matcher",
			rule:     "HostSNI(`*`) && ALPN(`h2`)",
			expected: 26,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.expected, GetRulePriority(test.rule))
		})
	}
}

func TestSNISpecificityCompare(t *testing.T) {
	testCases := []struct {
		desc     string
		a        string
		b        string
		expected int
	}{
		{
			desc:     "exact beats single wildcard",
			a:        "agent.example.com",
			b:        "*.example.com",
			expected: 1,
		},
		{
			desc:     "single-char exact beats single wildcard",
			a:        "a.example.com",
			b:        "*.example.com",
			expected: 1,
		},
		{
			desc:     "exact beats double wildcard",
			a:        "agent.example.com",
			b:        "**.example.com",
			expected: 1,
		},
		{
			desc:     "exact ties with exact",
			a:        "agent.example.com",
			b:        "agent.example.com",
			expected: 0,
		},
		{
			desc:     "single wildcard beats double wildcard with same suffix",
			a:        "*.example.com",
			b:        "**.example.com",
			expected: 1,
		},
		{
			desc:     "longer double wildcard suffix beats shorter double wildcard suffix",
			a:        "**.sub.example.com",
			b:        "**.example.com",
			expected: 1,
		},
		{
			desc:     "shorter double wildcard suffix loses to longer double wildcard suffix",
			a:        "**.example.com",
			b:        "**.sub.example.com",
			expected: -1,
		},
		{
			desc:     "same double wildcard ties",
			a:        "**.example.com",
			b:        "**.example.com",
			expected: 0,
		},
		{
			desc:     "trailing dot normalized for wildcard",
			a:        "**.example.com.",
			b:        "**.example.com",
			expected: 0,
		},
		{
			desc:     "wildcard beats catch-all",
			a:        "**.example.com",
			b:        "*",
			expected: 1,
		},
		{
			desc:     "catch-all beats none",
			a:        "*",
			b:        "",
			expected: 1,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			got := sniSpecificity(test.a).Compare(sniSpecificity(test.b))
			assert.Equal(t, test.expected, got)
		})
	}
}

func TestMuxerMatchRoute(t *testing.T) {
	testCases := []struct {
		desc         string
		rule         string
		syntax       string
		serverName   string
		remoteAddr   string
		protos       []string
		wantMatched  bool
		wantCatchAll bool
		wantSpec     SNISpecificity
	}{
		{
			desc:        "exact HostSNI",
			rule:        `HostSNI("agent.example.com")`,
			serverName:  "agent.example.com",
			wantMatched: true,
			wantSpec:    sniSpecificity("agent.example.com"),
		},
		{
			desc:        "double wildcard HostSNI",
			rule:        `HostSNI("**.example.com")`,
			serverName:  "agent.example.com",
			wantMatched: true,
			wantSpec:    sniSpecificity("**.example.com"),
		},
		{
			desc:         "bare catch-all HostSNI",
			rule:         `HostSNI("*")`,
			serverName:   "agent.example.com",
			wantMatched:  true,
			wantCatchAll: true,
			wantSpec:     sniSpecificity("*"),
		},
		{
			desc:         "deny-unknown-host catch-all with ALPN exclusions",
			rule:         "HostSNI(`*`) && !ALPN(`h2`) && !ALPN(`http/1.1`)",
			serverName:   "app.example.com",
			wantMatched:  true,
			wantCatchAll: false,
			wantSpec:     sniSpecificity("*"),
		},
		{
			desc:        "OR with wildcard first and exact second picks exact when exact matches",
			rule:        `HostSNI("**.example.com") || HostSNI("agent.example.com")`,
			serverName:  "agent.example.com",
			wantMatched: true,
			wantSpec:    sniSpecificity("agent.example.com"),
		},
		{
			desc:        "OR with wildcard and exact picks wildcard when only wildcard matches",
			rule:        `HostSNI("**.example.com") || HostSNI("agent.example.com")`,
			serverName:  "app.example.com",
			wantMatched: true,
			wantSpec:    sniSpecificity("**.example.com"),
		},
		{
			desc:        "OR where exact AND branch fails falls back to matching catch-all branch specificity",
			rule:        `(HostSNI("agent.example.com") && ALPN("custom")) || HostSNI("*")`,
			serverName:  "agent.example.com",
			protos:      []string{"h2"},
			wantMatched: true,
			wantSpec:    sniSpecificity("*"),
		},
		{
			desc:        "negated HostSNI does not produce positive specificity",
			rule:        `!HostSNI("other.example.com")`,
			serverName:  "agent.example.com",
			wantMatched: true,
			wantSpec:    SNISpecificity{},
		},
		{
			desc:        "ClientIP only has zero SNI specificity",
			rule:        `ClientIP("10.0.0.1")`,
			serverName:  "agent.example.com",
			remoteAddr:  "10.0.0.1:1234",
			wantMatched: true,
			wantSpec:    SNISpecificity{},
		},
		{
			desc:        "v2 syntax multi-host HostSNI exact match beats wildcard entry",
			rule:        `HostSNI("agent.example.com", "*")`,
			syntax:      "v2",
			serverName:  "agent.example.com",
			wantMatched: true,
			wantSpec:    sniSpecificity("agent.example.com"),
		},
		{
			desc:        "v2 syntax multi-host HostSNI wildcard fallback",
			rule:        `HostSNI("agent.example.com", "*")`,
			syntax:      "v2",
			serverName:  "other.example.com",
			wantMatched: true,
			wantSpec:    sniSpecificity("*"),
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			m, err := NewMuxer(nil)
			require.NoError(t, err)

			h := tcp.HandlerFunc(func(tcp.WriteCloser) {})
			require.NoError(t, m.AddRoute(test.rule, test.syntax, 0, "", h))

			remote := test.remoteAddr
			if remote == "" {
				remote = "127.0.0.1:1234"
			}
			connData, err := NewConnData(test.serverName, fakeAddr{addr: remote}, test.protos)
			require.NoError(t, err)

			res := m.MatchRoute(connData)
			if !test.wantMatched {
				assert.Nil(t, res.Handler)
				return
			}

			require.NotNil(t, res.Handler)
			assert.Equal(t, test.wantCatchAll, res.CatchAll)
			assert.Equal(t, test.wantSpec, res.SNISpecificity)
		})
	}
}

type fakeConn struct {
	call       map[string]int
	remoteAddr net.Addr
}

func (f *fakeConn) Read(b []byte) (n int, err error) {
	panic("implement me")
}

func (f *fakeConn) Write(b []byte) (n int, err error) {
	f.call[string(b)]++
	return len(b), nil
}

func (f *fakeConn) Close() error {
	panic("implement me")
}

func (f *fakeConn) LocalAddr() net.Addr {
	panic("implement me")
}

func (f *fakeConn) RemoteAddr() net.Addr {
	return f.remoteAddr
}

func (f *fakeConn) SetDeadline(t time.Time) error {
	panic("implement me")
}

func (f *fakeConn) SetReadDeadline(t time.Time) error {
	panic("implement me")
}

func (f *fakeConn) SetWriteDeadline(t time.Time) error {
	panic("implement me")
}

func (f *fakeConn) CloseWrite() error {
	panic("implement me")
}

type fakeAddr struct {
	addr string
}

func (f fakeAddr) String() string {
	return f.addr
}

func (f fakeAddr) Network() string {
	panic("Implement me")
}

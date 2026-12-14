package ingressnginx

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
)

func liftedRespondingTimeouts() *dynamic.RouterRespondingTimeouts {
	return &dynamic.RouterRespondingTimeouts{
		ReadTimeout:      new(ptypes.Duration(0)),
		WriteTimeout:     new(ptypes.Duration(0)),
		ReadIdleTimeout:  ptypes.Duration(60 * time.Second),
		WriteIdleTimeout: ptypes.Duration(60 * time.Second),
	}
}

func TestLiftRespondingTimeouts(t *testing.T) {
	own := &dynamic.RouterRespondingTimeouts{WriteTimeout: new(ptypes.Duration(5 * time.Second))}

	conf := &dynamic.Configuration{HTTP: &dynamic.HTTPConfiguration{Routers: map[string]*dynamic.Router{
		"root":  {Rule: "Host(`a`)"},
		"own":   {Rule: "Host(`b`)", RespondingTimeouts: own},
		"child": {Rule: "Host(`c`)", ParentRefs: []string{"root"}},
		"nil":   nil,
	}}}

	liftRespondingTimeouts(conf, ptypes.Duration(60*time.Second), ptypes.Duration(60*time.Second))

	assert.Equal(t, liftedRespondingTimeouts(), conf.HTTP.Routers["root"].RespondingTimeouts)
	assert.Same(t, own, conf.HTTP.Routers["own"].RespondingTimeouts, "a router with its own timeouts keeps them")
	assert.Nil(t, conf.HTTP.Routers["child"].RespondingTimeouts, "a child router must not repeat the timeouts of a parent")

	// Nothing to lift, and no panic.
	liftRespondingTimeouts(nil, 0, 0)
	liftRespondingTimeouts(&dynamic.Configuration{}, 0, 0)
}

// The clientBodyTimeout and sendTimeout options of the provider default to 60s, the NGINX defaults, and set the idle
// timeouts of every Ingress router. Zero means no idle limit on that side.
func TestIdleTimeoutsComeFromTheProviderOptions(t *testing.T) {
	var p Provider
	p.SetDefaults()
	assert.Equal(t, ptypes.Duration(60*time.Second), p.ClientBodyTimeout)
	assert.Equal(t, ptypes.Duration(60*time.Second), p.SendTimeout)

	for _, test := range []struct {
		desc             string
		body, send       ptypes.Duration
		wantRead, wantWr ptypes.Duration
	}{
		{desc: "set", body: ptypes.Duration(5 * time.Second), send: ptypes.Duration(7 * time.Second), wantRead: ptypes.Duration(5 * time.Second), wantWr: ptypes.Duration(7 * time.Second)},
		{desc: "zero is no idle limit", body: 0, send: 0, wantRead: 0, wantWr: 0},
		{desc: "a negative value is no idle limit", body: ptypes.Duration(-time.Second), send: ptypes.Duration(-time.Second), wantRead: 0, wantWr: 0},
	} {
		t.Run(test.desc, func(t *testing.T) {
			conf := &dynamic.Configuration{HTTP: &dynamic.HTTPConfiguration{Routers: map[string]*dynamic.Router{"r": {Rule: "Host(`a`)"}}}}
			liftRespondingTimeouts(conf, test.body, test.send)

			rt := conf.HTTP.Routers["r"].RespondingTimeouts
			require.NotNil(t, rt)
			assert.Equal(t, new(ptypes.Duration(0)), rt.ReadTimeout, "the entrypoint deadlines stay lifted")
			assert.Equal(t, new(ptypes.Duration(0)), rt.WriteTimeout, "the entrypoint deadlines stay lifted")
			assert.Equal(t, test.wantRead, rt.ReadIdleTimeout)
			assert.Equal(t, test.wantWr, rt.WriteIdleTimeout)
		})
	}
}

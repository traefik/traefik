package server

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	ptypes "github.com/traefik/paerser/types"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/config/runtime"
	"github.com/traefik/traefik/v3/pkg/config/static"
	udprouter "github.com/traefik/traefik/v3/pkg/server/router/udp"
	udpsvc "github.com/traefik/traefik/v3/pkg/server/service/udp"
	"github.com/traefik/traefik/v3/pkg/udp"
)

func TestShutdownUDPConn(t *testing.T) {
	ep := static.EntryPoint{
		Address: ":0",
		Transport: &static.EntryPointsTransport{
			LifeCycle: &static.LifeCycle{
				GraceTimeOut: ptypes.Duration(5 * time.Second),
			},
		},
	}
	ep.SetDefaults()

	entryPoint, err := NewUDPEntryPoint(&ep, "")
	require.NoError(t, err)

	go entryPoint.Start(t.Context())
	entryPoint.Switch(udp.HandlerFunc(func(conn *udp.Conn) {
		for {
			b := make([]byte, 1024*1024)
			n, err := conn.Read(b)
			if err != nil {
				return
			}

			// We control the termination, otherwise we would block on the Read above,
			// until conn is closed by a timeout.
			// Which means we would get an error,
			// and even though we are in a goroutine and the current test might be over,
			// go test would still yell at us if this happens while other tests are still running.
			if string(b[:n]) == "CLOSE" {
				return
			}
			_, _ = conn.Write(b[:n])
		}
	}))

	conn, err := net.Dial("udp", entryPoint.listener.Addr().String())
	require.NoError(t, err)

	// Start sending packets, to create a "session" with the server.
	requireEcho(t, "TEST", conn, time.Second)

	shutdownStartedChan := make(chan struct{})
	doneChan := make(chan struct{})
	go func() {
		close(shutdownStartedChan)
		entryPoint.Shutdown(t.Context())
		close(doneChan)
	}()

	// Wait until shutdown has started, and hopefully after 100 ms the listener has stopped accepting new sessions.
	<-shutdownStartedChan
	time.Sleep(100 * time.Millisecond)

	// Make sure that our session is still live even after the shutdown.
	requireEcho(t, "TEST2", conn, time.Second)

	// And make sure that on the other hand, opening new sessions is not possible anymore.
	conn2, err := net.Dial("udp", entryPoint.listener.Addr().String())
	require.NoError(t, err)

	_, err = conn2.Write([]byte("TEST"))
	// Packet is accepted, but dropped
	require.NoError(t, err)

	// Make sure that our session is yet again still live.
	// This is specifically to make sure we don't create a regression in listener's readLoop,
	// i.e. that we only terminate the listener's readLoop goroutine by closing its pConn.
	requireEcho(t, "TEST3", conn, time.Second)

	done := make(chan bool)
	go func() {
		defer close(done)
		b := make([]byte, 1024*1024)
		n, err := conn2.Read(b)
		require.Error(t, err)
		require.Equal(t, 0, n)
	}()

	conn2.Close()

	select {
	case <-done:
	case <-time.Tick(time.Second):
		t.Fatal("Timeout")
	}

	_, err = conn.Write([]byte("CLOSE"))
	require.NoError(t, err)

	select {
	case <-doneChan:
	case <-time.Tick(10 * time.Second):
		// In case we introduce a regression that would make the test wait forever.
		t.Fatal("Timeout during shutdown")
	}
}

func TestUDPEntryPoint_RemoveLastRouterStopsForwarding(t *testing.T) {
	backend, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = backend.Close() })

	received := make(chan string, 16)
	go func() {
		buf := make([]byte, 1024)
		for {
			n, addr, err := backend.ReadFrom(buf)
			if err != nil {
				return
			}
			received <- string(buf[:n])
			_, _ = backend.WriteTo(buf[:n], addr)
		}
	}()

	epConfig := static.EntryPoint{Address: "127.0.0.1:0"}
	epConfig.SetDefaults()
	entryPoint, err := NewUDPEntryPoint(&epConfig, "udp-test")
	require.NoError(t, err)
	go entryPoint.Start(t.Context())
	t.Cleanup(func() { _ = entryPoint.listener.Close() })

	conf := &runtime.Configuration{
		UDPServices: map[string]*runtime.UDPServiceInfo{
			"echo": {
				UDPService: &dynamic.UDPService{
					LoadBalancer: &dynamic.UDPServersLoadBalancer{
						Servers: []dynamic.UDPServer{{Address: backend.LocalAddr().String()}},
					},
				},
			},
		},
		UDPRouters: map[string]*runtime.UDPRouterInfo{
			"echo": {
				UDPRouter: &dynamic.UDPRouter{
					EntryPoints: []string{"udp-test"},
					Service:     "echo",
				},
			},
		},
	}

	entryPoints := UDPEntryPoints{"udp-test": entryPoint}
	buildAndSwitch := func() {
		manager := udprouter.NewManager(conf, udpsvc.NewManager(conf))
		entryPoints.Switch(manager.BuildHandlers(t.Context(), []string{"udp-test"}))
	}
	buildAndSwitch()

	beforeConn, err := net.Dial("udp", entryPoint.listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = beforeConn.Close() })
	require.NoError(t, beforeConn.SetDeadline(time.Now().Add(time.Second)))
	_, err = beforeConn.Write([]byte("before"))
	require.NoError(t, err)
	buf := make([]byte, 1024)
	n, err := beforeConn.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "before", string(buf[:n]))
	require.Equal(t, "before", <-received)

	conf.UDPRouters = map[string]*runtime.UDPRouterInfo{}
	buildAndSwitch()

	afterConn, err := net.Dial("udp", entryPoint.listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = afterConn.Close() })
	_, err = afterConn.Write([]byte("after"))
	require.NoError(t, err)

	select {
	case msg := <-received:
		t.Fatalf("UDP packet %q was forwarded to the backend after removing the last router", msg)
	case <-time.After(500 * time.Millisecond):
	}
}

// requireEcho tests that conn session is live and functional,
// by writing data through it,
// and expecting the same data as a response when reading on it.
// It fatals if the read blocks longer than timeout,
// which is useful to detect regressions that would make a test wait forever.
func requireEcho(t *testing.T, data string, conn io.ReadWriter, timeout time.Duration) {
	t.Helper()

	_, err := conn.Write([]byte(data))
	require.NoError(t, err)

	doneChan := make(chan struct{})
	go func() {
		b := make([]byte, 1024*1024)
		n, err := conn.Read(b)
		require.NoError(t, err)
		require.Equal(t, data, string(b[:n]))
		close(doneChan)
	}()

	select {
	case <-doneChan:
	case <-time.Tick(timeout):
		t.Fatalf("Timeout during echo for: %s", data)
	}
}

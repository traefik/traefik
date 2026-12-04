package fast

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnPool_ConnReuse(t *testing.T) {
	testCases := []struct {
		desc     string
		poolFn   func(pool *connPool)
		expected int
	}{
		{
			desc: "One connection",
			poolFn: func(pool *connPool) {
				c1, _ := pool.AcquireConn()
				pool.ReleaseConn(c1)
			},
			expected: 1,
		},
		{
			desc: "Two connections with release",
			poolFn: func(pool *connPool) {
				c1, _ := pool.AcquireConn()
				pool.ReleaseConn(c1)

				c2, _ := pool.AcquireConn()
				pool.ReleaseConn(c2)
			},
			expected: 1,
		},
		{
			desc: "Two concurrent connections",
			poolFn: func(pool *connPool) {
				c1, _ := pool.AcquireConn()
				c2, _ := pool.AcquireConn()

				pool.ReleaseConn(c1)
				pool.ReleaseConn(c2)
			},
			expected: 2,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var connAlloc int
			dialer := func() (net.Conn, error) {
				connAlloc++
				// The connection Read blocks so the readLoop stays parked in Peek, as it would on a real idle
				// connection, instead of erroring immediately and marking the connection broken before it is reused.
				return &mockConn{doneCh: make(chan struct{})}, nil
			}

			pool := newConnPool(2, 0, 0, dialer)
			test.poolFn(pool)

			assert.Equal(t, test.expected, connAlloc)
		})
	}
}

func TestConnPool_MaxIdleConn(t *testing.T) {
	testCases := []struct {
		desc        string
		poolFn      func(pool *connPool)
		maxIdleConn int
		expected    int
	}{
		{
			desc: "One connection",
			poolFn: func(pool *connPool) {
				c1, _ := pool.AcquireConn()
				pool.ReleaseConn(c1)
			},
			maxIdleConn: 1,
			expected:    1,
		},
		{
			desc: "Multiple connections with defered release",
			poolFn: func(pool *connPool) {
				for range 7 {
					c, _ := pool.AcquireConn()
					defer pool.ReleaseConn(c)
				}
			},
			maxIdleConn: 5,
			expected:    5,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var keepOpenedConn int
			dialer := func() (net.Conn, error) {
				keepOpenedConn++
				return &mockConn{
					doneCh: make(chan struct{}),
					closeFn: func() error {
						keepOpenedConn--
						return nil
					},
				}, nil
			}

			pool := newConnPool(test.maxIdleConn, 0, 0, dialer)
			test.poolFn(pool)

			assert.Equal(t, test.expected, keepOpenedConn)
		})
	}
}

func TestConnPool_CloseIdleConns(t *testing.T) {
	var dialed, closed int
	dialer := func() (net.Conn, error) {
		dialed++
		return &mockConn{
			doneCh: make(chan struct{}),
			closeFn: func() error {
				closed++
				return nil
			},
		}, nil
	}

	pool := newConnPool(2, 0, 0, dialer)

	c1, err := pool.AcquireConn()
	require.NoError(t, err)
	pool.ReleaseConn(c1)

	pool.closeIdleConns()
	assert.Equal(t, 1, closed)

	// The closed connection stays in the pool, but must never be handed out again.
	c2, err := pool.AcquireConn()
	require.NoError(t, err)
	assert.NotSame(t, c1, c2)
	assert.Equal(t, 2, dialed)
}

func TestGC(t *testing.T) {
	// TODO: make the test stable if possible.
	t.Skip("This test is flaky")

	var isDestroyed bool
	pools := map[string]*connPool{}
	dialer := func() (net.Conn, error) {
		c := &mockConn{closeFn: func() error {
			return nil
		}}
		return c, nil
	}

	pools["test"] = newConnPool(10, 1*time.Second, 0, dialer)
	runtime.SetFinalizer(pools["test"], func(p *connPool) {
		isDestroyed = true
	})
	c, err := pools["test"].AcquireConn()
	require.NoError(t, err)

	pools["test"].ReleaseConn(c)

	pools["test"].Close()

	delete(pools, "test")

	runtime.GC()

	require.True(t, isDestroyed)
}

type mockConn struct {
	closeFn func() error
	doneCh  chan struct{} // makes sure that the readLoop is blocking avoiding close.
}

func (m *mockConn) Read(_ []byte) (n int, err error) {
	<-m.doneCh
	return 0, nil
}

func (m *mockConn) Write(_ []byte) (n int, err error) {
	panic("implement me")
}

func (m *mockConn) Close() error {
	defer close(m.doneCh)
	if m.closeFn != nil {
		return m.closeFn()
	}
	return nil
}

func (m *mockConn) LocalAddr() net.Addr {
	panic("implement me")
}

func (m *mockConn) RemoteAddr() net.Addr {
	panic("implement me")
}

func (m *mockConn) SetDeadline(_ time.Time) error {
	panic("implement me")
}

func (m *mockConn) SetReadDeadline(_ time.Time) error {
	panic("implement me")
}

func (m *mockConn) SetWriteDeadline(_ time.Time) error {
	panic("implement me")
}

// A response carrying Connection: close ends its connection (RFC 9112 section 9.6):
// the backend will not serve another request on it, so the connection must not go
// back to the pool where the next request would write into it.
func TestConnPool_DoesNotReuseConnAfterConnectionClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	// The backend keeps its socket open after the response: Connection: close says it
	// will not serve another request on it, whether or not the FIN has arrived yet.
	keepOpen := make(chan struct{})
	t.Cleanup(func() { close(keepOpen) })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go func(conn net.Conn) {
				defer conn.Close()

				// Consume the request headers, then answer asking for the connection to close.
				br := bufio.NewReader(conn)
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}

					if line == "\r\n" {
						break
					}
				}

				_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"))
				<-keepOpen
			}(conn)
		}
	}()

	var dials int
	pool := newConnPool(2, 0, 0, func() (net.Conn, error) {
		dials++
		return net.Dial("tcp", ln.Addr().String())
	})
	t.Cleanup(pool.Close)

	co, err := pool.AcquireConn()
	require.NoError(t, err)

	// The request comes first: the read loop only picks up the response writer once it has bytes to read.
	co.expectedResponse.Store(true)
	_, err = co.Write([]byte("GET / HTTP/1.1\r\nHost: example.com\r\n\r\n"))
	require.NoError(t, err)
	co.RWCh <- rwWithUpgrade{ReqMethod: http.MethodGet, RW: httptest.NewRecorder()}

	select {
	case err := <-co.ErrCh:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout awaiting the response")
	}

	pool.ReleaseConn(co)

	second, err := pool.AcquireConn()
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	assert.Equal(t, 2, dials, "the next request must dial a new connection instead of reusing the closed one")
}

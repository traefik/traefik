package server

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/static"
	"github.com/traefik/traefik/v3/pkg/middlewares/requestdecorator"
	"golang.org/x/net/http2"
)

type writeCloserConn struct {
	net.Conn
}

func (writeCloserConn) CloseWrite() error {
	return nil
}

func TestHTTP2LatePrioritySettingDocumentation(t *testing.T) {
	var matching []string
	err := filepath.WalkDir("../../docs/content", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(content), "ERR_HTTP2_PROTOCOL_ERROR") && strings.Contains(string(content), "SETTINGS_NO_RFC7540_PRIORITIES") {
			matching = append(matching, string(content))
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, matching, "no HTTP/2 troubleshooting documentation covers ERR_HTTP2_PROTOCOL_ERROR and SETTINGS_NO_RFC7540_PRIORITIES")

	page := strings.Join(matching, "\n")
	for _, want := range []string{
		"ERR_HTTP2_PROTOCOL_ERROR",
		"SETTINGS_NO_RFC7540_PRIORITIES",
		"0x9",
		"first SETTINGS frame",
		"access log",
		"no per-entry point option",
		"upstream change in Go",
		"HTTP/1.1",
	} {
		assert.Contains(t, page, want)
	}

	nav, err := os.ReadFile("../../docs/mkdocs.yml")
	require.NoError(t, err)
	assert.Contains(t, string(nav), "reference/install-configuration/http2-troubleshooting.md")
}

func TestHTTP2ServerAdvertisesNoRFC7540Priorities(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = ln.Close()
	})

	configuration := &static.EntryPoint{}
	configuration.SetDefaults()

	httpServer, err := newHTTPServer(t.Context(), ln, configuration, true, requestdecorator.New(nil), "", nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = httpServer.Server.Close()
	})

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = clientConn.Close()
	})
	require.NoError(t, clientConn.SetDeadline(time.Now().Add(5*time.Second)))
	go httpServer.Forwarder.ServeTCP(writeCloserConn{Conn: serverConn})

	_, err = clientConn.Write([]byte(http2.ClientPreface))
	require.NoError(t, err)

	framer := http2.NewFramer(clientConn, clientConn)
	require.NoError(t, framer.WriteSettings())

	frame, err := framer.ReadFrame()
	require.NoError(t, err)

	settings, ok := frame.(*http2.SettingsFrame)
	require.True(t, ok)

	value, ok := settings.Value(http2.SettingID(0x9))
	require.True(t, ok)
	assert.Equal(t, uint32(1), value)
}

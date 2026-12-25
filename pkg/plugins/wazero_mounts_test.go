package plugins

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tetratelabs/wazero"
	experimentalsys "github.com/tetratelabs/wazero/experimental/sys"
	"github.com/tetratelabs/wazero/experimental/sysfs"
)

func TestRootFS_confined(t *testing.T) {
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644))

	mount := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(mount, "hello.txt"), []byte("hello"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(mount, "abs")))

	rel, err := filepath.Rel(mount, outside)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(rel, filepath.Join(mount, "rel")))

	rfs := &rootFS{dir: mount}

	for _, path := range []string{"abs/secret.txt", "rel/secret.txt", "../" + filepath.Base(outside) + "/secret.txt"} {
		_, errno := rfs.OpenFile(path, experimentalsys.O_RDONLY, 0)
		assert.NotEqual(t, experimentalsys.Errno(0), errno, path)

		_, errno = rfs.OpenFile(path, experimentalsys.O_WRONLY|experimentalsys.O_CREAT|experimentalsys.O_TRUNC, 0o644)
		assert.NotEqual(t, experimentalsys.Errno(0), errno, path)

		_, errno = rfs.Stat(path)
		assert.NotEqual(t, experimentalsys.Errno(0), errno, path)

		assert.NotEqual(t, experimentalsys.Errno(0), rfs.Unlink(path), path)
	}

	assert.Equal(t, experimentalsys.EPERM, rfs.Symlink("/", "rootlink"))
	_, err = os.Lstat(filepath.Join(mount, "rootlink"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	content, err := os.ReadFile(filepath.Join(outside, "secret.txt"))
	require.NoError(t, err)
	assert.Equal(t, "secret", string(content))

	f, errno := rfs.OpenFile("hello.txt", experimentalsys.O_RDONLY, 0)
	require.Equal(t, experimentalsys.Errno(0), errno)
	buf := make([]byte, 5)
	n, errno := f.Read(buf)
	require.Equal(t, experimentalsys.Errno(0), errno)
	assert.Equal(t, "hello", string(buf[:n]))
	assert.Equal(t, experimentalsys.Errno(0), f.Close())

	f, errno = rfs.OpenFile("sub/new.txt", experimentalsys.O_WRONLY|experimentalsys.O_CREAT, 0o644)
	assert.Equal(t, experimentalsys.ENOENT, errno)
	assert.Nil(t, f)

	require.Equal(t, experimentalsys.Errno(0), rfs.Mkdir("sub", 0o755))
	f, errno = rfs.OpenFile("sub/new.txt", experimentalsys.O_WRONLY|experimentalsys.O_CREAT|experimentalsys.O_TRUNC, 0o644)
	require.Equal(t, experimentalsys.Errno(0), errno)
	_, errno = f.Write([]byte("written"))
	require.Equal(t, experimentalsys.Errno(0), errno)
	assert.Equal(t, experimentalsys.Errno(0), f.Truncate(3))
	assert.Equal(t, experimentalsys.Errno(0), f.Close())

	content, err = os.ReadFile(filepath.Join(mount, "sub", "new.txt"))
	require.NoError(t, err)
	assert.Equal(t, "wri", string(content))

	readOnly := &sysfs.ReadFS{FS: rfs}
	_, errno = readOnly.OpenFile("hello.txt", experimentalsys.O_WRONLY, 0)
	assert.NotEqual(t, experimentalsys.Errno(0), errno)
}

func TestWasmMiddleware_mountSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOP-SECRET-CONTENT"), 0o644))

	mount := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(mount, "link")))

	builder := &wasmMiddlewareBuilder{
		path:     "./fixtures/withoutsocket/plugin.wasm",
		cache:    wazero.NewCompilationCache(),
		settings: Settings{Mounts: []string{mount + ":/data"}},
	}

	ctx := log.Logger.WithContext(t.Context())
	cfg := reflect.ValueOf(map[string]any{"file": "/data/link/secret.txt"})

	m, applyCtx, err := builder.buildMiddleware(ctx, http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		rw.WriteHeader(http.StatusTeapot)
	}), cfg, "test")
	require.NoError(t, err)

	rw := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(applyCtx(ctx), http.MethodGet, "/", http.NoBody)

	m.ServeHTTP(rw, req)

	assert.Equal(t, http.StatusInternalServerError, rw.Code)
	assert.NotContains(t, rw.Body.String(), "TOP-SECRET-CONTENT")
}

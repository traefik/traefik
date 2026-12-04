//go:build linux || darwin

package plugins

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/stealthrocket/wasi-go"
	wasiunix "github.com/stealthrocket/wasi-go/systems/unix"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfineMounts(t *testing.T) {
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOP-SECRET-CONTENT"), 0o644))

	mount := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(mount, "hello.txt"), []byte("hello"), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(mount, "sub"), 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(mount, "abs")))
	require.NoError(t, os.Symlink("hello.txt", filepath.Join(mount, "inside")))

	rel, err := filepath.Rel(mount, outside)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(rel, filepath.Join(mount, "rel")))
	require.NoError(t, os.Symlink(filepath.Join(rel, "secret.txt"), filepath.Join(mount, "relfile")))

	ctx := t.Context()
	system, preopen := newConfinedTestSystem(t, mount)

	open := func(dir wasi.FD, p string, openFlags wasi.OpenFlags, rights wasi.Rights) (wasi.FD, wasi.Errno) {
		return system.PathOpen(ctx, dir, wasi.SymlinkFollow, p, openFlags, rights, rights, 0)
	}

	for _, p := range []string{
		"abs/secret.txt",
		"rel/secret.txt",
		"relfile",
		"..",
		"../" + filepath.Base(outside) + "/secret.txt",
		"sub/../../" + filepath.Base(outside) + "/secret.txt",
		filepath.Join(outside, "secret.txt"),
	} {
		_, errno := open(preopen, p, 0, wasi.FDReadRight)
		assert.NotEqual(t, wasi.ESUCCESS, errno, p)

		_, errno = open(preopen, p, wasi.OpenCreate|wasi.OpenTruncate, wasi.FDWriteRight)
		assert.NotEqual(t, wasi.ESUCCESS, errno, p)

		_, errno = system.PathFileStatGet(ctx, preopen, wasi.SymlinkFollow, p)
		assert.NotEqual(t, wasi.ESUCCESS, errno, p)

		if p == "relfile" {
			// Unlink and rename act on the link itself.
			continue
		}

		assert.NotEqual(t, wasi.ESUCCESS, system.PathUnlinkFile(ctx, preopen, p), p)
		assert.NotEqual(t, wasi.ESUCCESS, system.PathRename(ctx, preopen, p, preopen, "moved"), p)
	}

	assert.Equal(t, wasi.EPERM, system.PathSymlink(ctx, "/", preopen, "rootlink"))
	_, err = os.Lstat(filepath.Join(mount, "rootlink"))
	require.ErrorIs(t, err, os.ErrNotExist)

	content, err := os.ReadFile(filepath.Join(outside, "secret.txt"))
	require.NoError(t, err)
	assert.Equal(t, "TOP-SECRET-CONTENT", string(content))

	// Symbolic links staying in the mount are followed.
	fd, errno := open(preopen, "inside", 0, wasi.FDReadRight)
	require.Equal(t, wasi.ESUCCESS, errno)
	assert.Equal(t, "hello", readAll(t, system, fd))

	// ".." is resolved from a subdirectory, as long as it stays in the mount.
	sub, errno := open(preopen, "sub", wasi.OpenDirectory, wasi.DirectoryRights|wasi.FileRights)
	require.Equal(t, wasi.ESUCCESS, errno)

	fd, errno = open(sub, "../hello.txt", 0, wasi.FDReadRight)
	require.Equal(t, wasi.ESUCCESS, errno)
	assert.Equal(t, "hello", readAll(t, system, fd))

	_, errno = open(sub, "../../"+filepath.Base(outside)+"/secret.txt", 0, wasi.FDReadRight)
	assert.Equal(t, wasi.EPERM, errno)

	fd, errno = open(sub, "new.txt", wasi.OpenCreate|wasi.OpenTruncate, wasi.FDWriteRight)
	require.Equal(t, wasi.ESUCCESS, errno)
	_, errno = system.FDWrite(ctx, fd, []wasi.IOVec{[]byte("written")})
	require.Equal(t, wasi.ESUCCESS, errno)
	require.Equal(t, wasi.ESUCCESS, system.FDClose(ctx, fd))

	require.Equal(t, wasi.ESUCCESS, system.PathRename(ctx, sub, "new.txt", preopen, "renamed.txt"))
	content, err = os.ReadFile(filepath.Join(mount, "renamed.txt"))
	require.NoError(t, err)
	assert.Equal(t, "written", string(content))
}

func TestConfineMounts_concurrent(t *testing.T) {
	mount := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(mount, "hello.txt"), []byte("hello"), 0o644))

	ctx := t.Context()
	system, preopen := newConfinedTestSystem(t, mount)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				_, errno := system.PathFileStatGet(ctx, preopen, wasi.SymlinkFollow, "hello.txt")
				assert.Equal(t, wasi.ESUCCESS, errno)

				fd, errno := system.PathOpen(ctx, preopen, wasi.SymlinkFollow, "hello.txt", 0, wasi.FDReadRight, wasi.FDReadRight, 0)
				if assert.Equal(t, wasi.ESUCCESS, errno) {
					assert.Equal(t, wasi.ESUCCESS, system.FDClose(ctx, fd))
				}
			}
		})
	}
	wg.Wait()
}

func newConfinedTestSystem(t *testing.T, mount string) (wasi.System, wasi.FD) {
	t.Helper()

	dirFD, err := syscall.Open(mount, syscall.O_DIRECTORY, 0)
	require.NoError(t, err)

	unixSystem := &wasiunix.System{}
	preopen := unixSystem.Preopen(wasiunix.FD(dirFD), mount, wasi.FDStat{
		FileType:         wasi.DirectoryType,
		RightsBase:       wasi.DirectoryRights,
		RightsInheriting: wasi.DirectoryRights | wasi.FileRights,
	})

	system := confineMounts(unixSystem)
	t.Cleanup(func() { _ = system.Close(t.Context()) })

	return system, preopen
}

func readAll(t *testing.T, system wasi.System, fd wasi.FD) string {
	t.Helper()

	buf := make([]byte, 64)
	n, errno := system.FDRead(t.Context(), fd, []wasi.IOVec{buf})
	require.Equal(t, wasi.ESUCCESS, errno)
	require.Equal(t, wasi.ESUCCESS, system.FDClose(t.Context(), fd))

	return string(buf[:n])
}

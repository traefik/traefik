//go:build linux || darwin

package plugins

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"

	"github.com/stealthrocket/wasi-go"
	wasiunix "github.com/stealthrocket/wasi-go/systems/unix"
	"golang.org/x/sys/unix"
)

// maxSymlinks is the number of symbolic links followed before failing with ELOOP, like Linux.
const maxSymlinks = 40

// confineMounts confines the guest path operations to the preopened directories.
// wasi-go resolves guest paths with openat on the host, which follows symbolic links and ".." outside the directory.
// Each path is resolved here with an os.Root on the preopened directory:
// the parent directory is opened in the os.Root, registered as a temporary descriptor,
// and the operation is delegated to wasi-go on the last path element, without following a symbolic link.
func confineMounts(system wasi.System) wasi.System {
	unixSystem, ok := system.(*wasiunix.System)
	if !ok {
		return &confinedSystem{System: system}
	}
	return &confinedSystem{System: system, unix: unixSystem, files: map[wasi.FD]mountPath{}}
}

// mountPath is the location of an opened file: rel is relative to the preopened directory mount.
type mountPath struct {
	mount string
	rel   string
}

type confinedSystem struct {
	wasi.System

	// unix is nil when the system is not a wasi-go unix system, and then every path operation fails.
	unix *wasiunix.System

	// mu guards files and the descriptors registered by openParent:
	// the system is shared by the guests of a middleware, which handle requests concurrently.
	// The operations wasi-go handles alone are not guarded.
	mu    sync.Mutex
	files map[wasi.FD]mountPath
}

func (s *confinedSystem) FDClose(ctx context.Context, fd wasi.FD) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	errno := s.System.FDClose(ctx, fd)
	if errno == wasi.ESUCCESS {
		delete(s.files, fd)
	}
	return errno
}

func (s *confinedSystem) FDRenumber(ctx context.Context, from, to wasi.FD) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	errno := s.System.FDRenumber(ctx, from, to)
	if errno != wasi.ESUCCESS {
		return errno
	}

	if file, ok := s.files[from]; ok {
		s.files[to] = file
	} else {
		delete(s.files, to)
	}
	delete(s.files, from)

	return wasi.ESUCCESS
}

func (s *confinedSystem) PathCreateDirectory(ctx context.Context, fd wasi.FD, p string) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, name, errno := s.at(ctx, fd, p, false)
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, dir)

	return s.System.PathCreateDirectory(ctx, dir, name)
}

func (s *confinedSystem) PathFileStatGet(ctx context.Context, fd wasi.FD, lookupFlags wasi.LookupFlags, p string) (wasi.FileStat, wasi.Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, name, errno := s.at(ctx, fd, p, lookupFlags.Has(wasi.SymlinkFollow))
	if errno != wasi.ESUCCESS {
		return wasi.FileStat{}, errno
	}
	defer s.release(ctx, dir)

	return s.System.PathFileStatGet(ctx, dir, lookupFlags&^wasi.SymlinkFollow, name)
}

func (s *confinedSystem) PathFileStatSetTimes(ctx context.Context, fd wasi.FD, lookupFlags wasi.LookupFlags, p string, accessTime, modifyTime wasi.Timestamp, fstFlags wasi.FSTFlags) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, name, errno := s.at(ctx, fd, p, lookupFlags.Has(wasi.SymlinkFollow))
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, dir)

	return s.System.PathFileStatSetTimes(ctx, dir, lookupFlags&^wasi.SymlinkFollow, name, accessTime, modifyTime, fstFlags)
}

func (s *confinedSystem) PathLink(ctx context.Context, fd wasi.FD, lookupFlags wasi.LookupFlags, oldPath string, newFD wasi.FD, newPath string) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	oldDir, oldName, errno := s.at(ctx, fd, oldPath, lookupFlags.Has(wasi.SymlinkFollow))
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, oldDir)

	newDir, newName, errno := s.at(ctx, newFD, newPath, false)
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, newDir)

	return s.System.PathLink(ctx, oldDir, lookupFlags&^wasi.SymlinkFollow, oldName, newDir, newName)
}

func (s *confinedSystem) PathOpen(ctx context.Context, fd wasi.FD, lookupFlags wasi.LookupFlags, p string, openFlags wasi.OpenFlags, rightsBase, rightsInheriting wasi.Rights, fdFlags wasi.FDFlags) (wasi.FD, wasi.Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	file, errno := s.resolve(ctx, fd, p, lookupFlags.Has(wasi.SymlinkFollow))
	if errno != wasi.ESUCCESS {
		return -1, errno
	}

	dir, name, errno := s.openParent(fd, file)
	if errno != wasi.ESUCCESS {
		return -1, errno
	}
	defer s.release(ctx, dir)

	newFD, errno := s.System.PathOpen(ctx, dir, lookupFlags&^wasi.SymlinkFollow, name, openFlags, rightsBase, rightsInheriting, fdFlags)
	if errno != wasi.ESUCCESS {
		return -1, errno
	}

	s.files[newFD] = file
	return newFD, wasi.ESUCCESS
}

func (s *confinedSystem) PathReadLink(ctx context.Context, fd wasi.FD, p string, buffer []byte) (int, wasi.Errno) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, name, errno := s.at(ctx, fd, p, false)
	if errno != wasi.ESUCCESS {
		return 0, errno
	}
	defer s.release(ctx, dir)

	return s.System.PathReadLink(ctx, dir, name, buffer)
}

func (s *confinedSystem) PathRemoveDirectory(ctx context.Context, fd wasi.FD, p string) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, name, errno := s.at(ctx, fd, p, false)
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, dir)

	return s.System.PathRemoveDirectory(ctx, dir, name)
}

func (s *confinedSystem) PathRename(ctx context.Context, fd wasi.FD, oldPath string, newFD wasi.FD, newPath string) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	oldDir, oldName, errno := s.at(ctx, fd, oldPath, false)
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, oldDir)

	newDir, newName, errno := s.at(ctx, newFD, newPath, false)
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, newDir)

	return s.System.PathRename(ctx, oldDir, oldName, newDir, newName)
}

// PathSymlink is denied: the host, which does not resolve paths through an os.Root,
// could follow the link outside the mounted directory.
func (s *confinedSystem) PathSymlink(_ context.Context, _ string, _ wasi.FD, _ string) wasi.Errno {
	return wasi.EPERM
}

func (s *confinedSystem) PathUnlinkFile(ctx context.Context, fd wasi.FD, p string) wasi.Errno {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, name, errno := s.at(ctx, fd, p, false)
	if errno != wasi.ESUCCESS {
		return errno
	}
	defer s.release(ctx, dir)

	return s.System.PathUnlinkFile(ctx, dir, name)
}

// at opens the parent directory of p, resolved from the directory fd.
// It returns a temporary descriptor on the parent directory, which must be released, and the last element of the path.
// When follow is true, the symbolic links of the last element are resolved too.
func (s *confinedSystem) at(ctx context.Context, fd wasi.FD, p string, follow bool) (wasi.FD, string, wasi.Errno) {
	file, errno := s.resolve(ctx, fd, p, follow)
	if errno != wasi.ESUCCESS {
		return -1, "", errno
	}
	return s.openParent(fd, file)
}

// resolve returns the location of p, resolved from the directory fd.
// It fails when the path, or a symbolic link of its last element when follow is true, leaves the mount.
// The other symbolic links are resolved by the os.Root in openParent.
func (s *confinedSystem) resolve(ctx context.Context, fd wasi.FD, p string, follow bool) (mountPath, wasi.Errno) {
	if s.unix == nil {
		return mountPath{}, wasi.ENOTSUP
	}

	dir, errno := s.lookup(ctx, fd)
	if errno != wasi.ESUCCESS {
		return mountPath{}, errno
	}

	if p == "" {
		return mountPath{}, wasi.ENOENT
	}

	rel, ok := joinRel(dir.rel, p)
	if !ok {
		return mountPath{}, wasi.EPERM
	}

	if !follow {
		return mountPath{mount: dir.mount, rel: rel}, wasi.ESUCCESS
	}

	root, err := os.OpenRoot(dir.mount)
	if err != nil {
		return mountPath{}, makeErrno(err)
	}
	defer func() { _ = root.Close() }()

	for range maxSymlinks {
		info, err := root.Lstat(rel)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			// The operation reports the error, if any.
			return mountPath{mount: dir.mount, rel: rel}, wasi.ESUCCESS
		}

		target, err := root.Readlink(rel)
		if err != nil {
			return mountPath{}, makeErrno(err)
		}

		rel, ok = joinRel(path.Dir(rel), target)
		if !ok {
			return mountPath{}, wasi.EPERM
		}
	}

	return mountPath{}, wasi.ELOOP
}

// openParent opens the parent directory of file in an os.Root on its mount,
// and registers it in the file table with the rights of the directory fd.
// The operation is then delegated to wasi-go on the last element of the path:
// wasi-go does not follow a symbolic link there, as the callers remove the SymlinkFollow flag.
func (s *confinedSystem) openParent(fd wasi.FD, file mountPath) (wasi.FD, string, wasi.Errno) {
	_, stat, errno := s.unix.LookupFD(fd, 0)
	if errno != wasi.ESUCCESS {
		return -1, "", errno
	}

	root, err := os.OpenRoot(file.mount)
	if err != nil {
		return -1, "", makeErrno(err)
	}
	defer func() { _ = root.Close() }()

	parent, err := root.Open(path.Dir(file.rel))
	if err != nil {
		return -1, "", makeErrno(err)
	}
	defer func() { _ = parent.Close() }()

	info, err := parent.Stat()
	if err != nil {
		return -1, "", makeErrno(err)
	}
	if !info.IsDir() {
		return -1, "", wasi.ENOTDIR
	}

	// The descriptor is duplicated as the file table closes it when released.
	dupFD, err := unix.FcntlInt(parent.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return -1, "", makeErrno(err)
	}

	stat.FileType = wasi.DirectoryType
	return s.unix.Register(wasiunix.FD(dupFD), stat), path.Base(file.rel), wasi.ESUCCESS
}

func (s *confinedSystem) release(ctx context.Context, dir wasi.FD) {
	_ = s.unix.FDClose(ctx, dir)
}

// lookup returns the location of fd, which is either a preopened directory or a file opened by the guest.
func (s *confinedSystem) lookup(ctx context.Context, fd wasi.FD) (mountPath, wasi.Errno) {
	if file, ok := s.files[fd]; ok {
		return file, wasi.ESUCCESS
	}

	if _, _, errno := s.unix.LookupFD(fd, 0); errno != wasi.ESUCCESS {
		return mountPath{}, errno
	}

	// Descriptors opened by the guest are all tracked, so it can only be a preopened directory.
	mount, errno := s.System.FDPreStatDirName(ctx, fd)
	if errno != wasi.ESUCCESS {
		return mountPath{}, wasi.ENOTDIR
	}

	file := mountPath{mount: mount, rel: "."}
	s.files[fd] = file

	return file, wasi.ESUCCESS
}

// joinRel joins p to the relative path dir, and reports whether the result stays beneath the mount.
func joinRel(dir, p string) (string, bool) {
	if path.IsAbs(p) {
		return "", false
	}

	rel := path.Clean(path.Join(dir, p))
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}

	return rel, true
}

// makeErrno converts err to an errno.
// wasi.MakeErrno panics on errors without errno, like the one os.Root returns when a path escapes the root.
func makeErrno(err error) wasi.Errno {
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return wasi.MakeErrno(errno)
	}

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return wasi.ENOENT
	case errors.Is(err, fs.ErrExist):
		return wasi.EEXIST
	default:
		return wasi.EPERM
	}
}

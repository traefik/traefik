package plugins

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	experimentalsys "github.com/tetratelabs/wazero/experimental/sys"
	"github.com/tetratelabs/wazero/experimental/sysfs"
	"github.com/tetratelabs/wazero/sys"
)

// withRootMount mounts the host directory hostPath at guestPath.
// It replaces wazero's DirFS, which resolves guest paths through the host kernel and follows symbolic links:
// a guest could create a link to escape the mounted directory.
func withRootMount(fsConfig wazero.FSConfig, hostPath, guestPath string, readOnly bool) wazero.FSConfig {
	var dirFS experimentalsys.FS = &rootFS{dir: hostPath}
	if readOnly {
		dirFS = &sysfs.ReadFS{FS: dirFS}
	}
	return fsConfig.(sysfs.FSConfig).WithSysFSMount(dirFS, guestPath)
}

// rootFS is a wazero sys.FS resolving every path in an os.Root on dir, so paths cannot escape dir.
// The os.Root is opened for each operation: the middleware has no hook to close a long-lived one.
type rootFS struct {
	experimentalsys.UnimplementedFS

	dir string
}

func (r *rootFS) String() string {
	return r.dir
}

// OpenFile implements the same method as documented on sys.FS.
func (r *rootFS) OpenFile(path string, flag experimentalsys.Oflag, perm fs.FileMode) (experimentalsys.File, experimentalsys.Errno) {
	if flag&experimentalsys.O_NOFOLLOW != 0 {
		st, errno := r.Lstat(path)
		if errno == 0 && st.Mode&fs.ModeSymlink != 0 {
			return nil, experimentalsys.ELOOP
		}
	}

	opener := &rootOpener{fs: r, flag: toOSFlag(flag), perm: perm}

	// AdaptFS implements the file operations (read, stat, readdir, ...) on the fs.File returned by the opener.
	f, errno := (&sysfs.AdaptFS{FS: opener}).OpenFile(path, flag, perm)
	if errno != 0 {
		return nil, errno
	}

	// AdaptFS opens a directory again when the guest rewinds it: it must not be created or truncated again.
	opener.flag &^= os.O_CREATE | os.O_EXCL | os.O_TRUNC

	if flag&experimentalsys.O_DIRECTORY != 0 {
		if isDir, errno := f.IsDir(); errno != 0 || !isDir {
			_ = f.Close()
			if errno == 0 {
				errno = experimentalsys.ENOTDIR
			}
			return nil, errno
		}
	}

	return &rootFile{File: f, opener: opener, append: flag&experimentalsys.O_APPEND != 0}, 0
}

// Lstat implements the same method as documented on sys.FS.
func (r *rootFS) Lstat(path string) (st sys.Stat_t, errno experimentalsys.Errno) {
	errno = r.do(func(root *os.Root) error {
		info, err := root.Lstat(rootPath(path))
		if err == nil {
			st = sys.NewStat_t(info)
		}
		return err
	})
	return st, errno
}

// Stat implements the same method as documented on sys.FS.
func (r *rootFS) Stat(path string) (st sys.Stat_t, errno experimentalsys.Errno) {
	errno = r.do(func(root *os.Root) error {
		info, err := root.Stat(rootPath(path))
		if err == nil {
			st = sys.NewStat_t(info)
		}
		return err
	})
	return st, errno
}

// Mkdir implements the same method as documented on sys.FS.
func (r *rootFS) Mkdir(path string, perm fs.FileMode) experimentalsys.Errno {
	errno := r.do(func(root *os.Root) error { return root.Mkdir(rootPath(path), perm) })
	if errno == experimentalsys.ENOTDIR {
		// Same as wazero's DirFS.
		return experimentalsys.ENOENT
	}
	return errno
}

// Chmod implements the same method as documented on sys.FS.
func (r *rootFS) Chmod(path string, perm fs.FileMode) experimentalsys.Errno {
	return r.do(func(root *os.Root) error { return root.Chmod(rootPath(path), perm) })
}

// Rename implements the same method as documented on sys.FS.
func (r *rootFS) Rename(from, to string) experimentalsys.Errno {
	return r.do(func(root *os.Root) error { return root.Rename(rootPath(from), rootPath(to)) })
}

// Rmdir implements the same method as documented on sys.FS.
func (r *rootFS) Rmdir(path string) experimentalsys.Errno {
	st, errno := r.Lstat(path)
	if errno != 0 {
		return errno
	}
	if st.Mode&fs.ModeDir == 0 {
		return experimentalsys.ENOTDIR
	}
	return r.do(func(root *os.Root) error { return root.Remove(rootPath(path)) })
}

// Unlink implements the same method as documented on sys.FS.
func (r *rootFS) Unlink(path string) experimentalsys.Errno {
	st, errno := r.Lstat(path)
	if errno != 0 {
		return errno
	}
	if st.Mode&fs.ModeDir != 0 {
		return experimentalsys.EISDIR
	}
	return r.do(func(root *os.Root) error { return root.Remove(rootPath(path)) })
}

// Link implements the same method as documented on sys.FS.
func (r *rootFS) Link(oldPath, newPath string) experimentalsys.Errno {
	return r.do(func(root *os.Root) error { return root.Link(rootPath(oldPath), rootPath(newPath)) })
}

// Symlink implements the same method as documented on sys.FS.
// The guest cannot create symbolic links: the host, which does not resolve paths through an os.Root,
// could follow them outside the mounted directory.
func (r *rootFS) Symlink(_, _ string) experimentalsys.Errno {
	return experimentalsys.EPERM
}

// Readlink implements the same method as documented on sys.FS.
func (r *rootFS) Readlink(path string) (dst string, errno experimentalsys.Errno) {
	errno = r.do(func(root *os.Root) error {
		var err error
		dst, err = root.Readlink(rootPath(path))
		return err
	})
	return filepath.ToSlash(dst), errno
}

// Utimens implements the same method as documented on sys.FS.
func (r *rootFS) Utimens(path string, atim, mtim int64) experimentalsys.Errno {
	// The zero time.Time leaves the time unchanged.
	toTime := func(t int64) time.Time {
		if t == experimentalsys.UTIME_OMIT {
			return time.Time{}
		}
		return time.Unix(0, t)
	}
	return r.do(func(root *os.Root) error { return root.Chtimes(rootPath(path), toTime(atim), toTime(mtim)) })
}

func (r *rootFS) do(fn func(root *os.Root) error) experimentalsys.Errno {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return experimentalsys.UnwrapOSError(err)
	}
	defer func() { _ = root.Close() }()

	return experimentalsys.UnwrapOSError(fn(root))
}

// rootOpener is the fs.FS given to sysfs.AdaptFS: it opens files in the rootFS with the flags of rootFS.OpenFile.
type rootOpener struct {
	fs   *rootFS
	flag int
	perm fs.FileMode

	// file is the last opened file.
	file *os.File
}

func (o *rootOpener) Open(name string) (fs.File, error) {
	root, err := os.OpenRoot(o.fs.dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	f, err := root.OpenFile(rootPath(name), o.flag, o.perm)
	if err != nil {
		return nil, err
	}

	o.file = f
	return f, nil
}

// rootFile adds the operations sysfs.AdaptFS does not support.
type rootFile struct {
	experimentalsys.File

	opener *rootOpener
	append bool
}

// IsAppend implements the same method as documented on sys.File.
func (f *rootFile) IsAppend() bool {
	return f.append
}

// Truncate implements the same method as documented on sys.File.
func (f *rootFile) Truncate(size int64) experimentalsys.Errno {
	if size < 0 {
		return experimentalsys.EINVAL
	}
	return experimentalsys.UnwrapOSError(f.opener.file.Truncate(size))
}

// Sync implements the same method as documented on sys.File.
func (f *rootFile) Sync() experimentalsys.Errno {
	return experimentalsys.UnwrapOSError(f.opener.file.Sync())
}

// Datasync implements the same method as documented on sys.File.
func (f *rootFile) Datasync() experimentalsys.Errno {
	return experimentalsys.UnwrapOSError(f.opener.file.Sync())
}

// rootPath converts a wazero path, relative to the mount, to an os.Root path.
func rootPath(path string) string {
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return "."
	}
	return path
}

func toOSFlag(flag experimentalsys.Oflag) int {
	var osFlag int
	switch {
	case flag&experimentalsys.O_RDWR != 0:
		osFlag = os.O_RDWR
	case flag&experimentalsys.O_WRONLY != 0:
		osFlag = os.O_WRONLY
	default:
		osFlag = os.O_RDONLY
	}

	if flag&experimentalsys.O_APPEND != 0 {
		osFlag |= os.O_APPEND
	}
	if flag&experimentalsys.O_CREAT != 0 {
		osFlag |= os.O_CREATE
	}
	if flag&experimentalsys.O_EXCL != 0 {
		osFlag |= os.O_EXCL
	}
	if flag&experimentalsys.O_SYNC != 0 {
		osFlag |= os.O_SYNC
	}
	if flag&experimentalsys.O_TRUNC != 0 {
		osFlag |= os.O_TRUNC
	}

	return osFlag
}

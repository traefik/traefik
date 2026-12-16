package file

import (
	"crypto/sha256"
	"os"
	"sync"

	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/types"
)

// buildCache keeps what a build read and decoded, so that the next build only decodes the files whose content changed
// and only reads the certificates that changed on disk.
// Decoding is most of the cost of a build: rebuilding a large directory on every file event made the provider
// allocate hundreds of MiB per reload, even when a single small file had changed.
type buildCache struct {
	mu sync.Mutex

	// generation is incremented on every build, entries not used by the latest successful build are dropped.
	generation uint64

	configurations map[string]*cachedConfiguration
	files          map[string]*cachedFile
}

type cachedConfiguration struct {
	generation uint64
	// sum is the hash of the rendered content, so that a template whose output depends on its environment
	// is decoded again when its output changes.
	sum [sha256.Size]byte
	// configuration is the decoded content, before the files it references are read.
	// It must not be modified: callers get a copy.
	configuration *dynamic.Configuration
}

type cachedFile struct {
	generation uint64
	info       os.FileInfo
	content    string
}

func newBuildCache() *buildCache {
	return &buildCache{
		configurations: make(map[string]*cachedConfiguration),
		files:          make(map[string]*cachedFile),
	}
}

// begin starts a build, the cache must not be used by another build until end is called.
// A nil cache, for a provider that was not initialized, reads and decodes everything on every build.
func (c *buildCache) begin() {
	if c == nil {
		return
	}

	c.mu.Lock()
	c.generation++
}

// end finishes a build, and drops the entries it did not use when it succeeded.
func (c *buildCache) end(success bool) {
	if c == nil {
		return
	}

	defer c.mu.Unlock()

	if !success {
		return
	}

	for name, entry := range c.configurations {
		if entry.generation != c.generation {
			delete(c.configurations, name)
		}
	}

	for name, entry := range c.files {
		if entry.generation != c.generation {
			delete(c.files, name)
		}
	}
}

// decode returns a copy of the configuration decoded from content, decoding it only when it changed since the last build.
func (c *buildCache) decode(filename, content string, decode func(string, string) (*dynamic.Configuration, error)) (*dynamic.Configuration, error) {
	if c == nil {
		return decode(filename, content)
	}

	sum := sha256.Sum256([]byte(content))

	if entry, ok := c.configurations[filename]; ok && entry.sum == sum {
		entry.generation = c.generation
		return entry.configuration.DeepCopy(), nil
	}

	configuration, err := decode(filename, content)
	if err != nil {
		return nil, err
	}

	c.configurations[filename] = &cachedConfiguration{
		generation:    c.generation,
		sum:           sum,
		configuration: configuration.DeepCopy(),
	}

	return configuration, nil
}

// read returns the content of the given file or content, reading a file again only when it was replaced or modified.
// Comparing the file identity catches files replaced with a rename, which is how certificates are usually renewed.
func (c *buildCache) read(f types.FileOrContent) (string, error) {
	if c == nil {
		content, err := f.Read()
		return string(content), err
	}

	name := f.String()

	info, err := os.Stat(name)
	if err != nil {
		// Not a path, the value is the content itself.
		return name, nil
	}

	if entry, ok := c.files[name]; ok && sameFile(entry.info, info) {
		entry.generation = c.generation
		return entry.content, nil
	}

	content, err := os.ReadFile(name)
	if err != nil {
		return "", err
	}

	entry := &cachedFile{
		generation: c.generation,
		info:       info,
		content:    string(content),
	}
	c.files[name] = entry

	return entry.content, nil
}

func sameFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

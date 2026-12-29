package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/testhelpers"
)

const (
	basicUserTest            = "test:$apr1$H6uskkkW$IgXLP6ewTrSuBkTrqE8wj/\n"
	basicUserTest2           = "test2:$apr1$d9hr9HBB$4HxwgUir3HP4EsggP/QNo0\n"
	basicUserTest2Overridden = "test2:$apr1$mK.GtItK$ncnLYvNLek0weXdxo68690"

	digestUserTest  = "test:traefik:a2688e031edb4be6a3797f3882655c05\n"
	digestUserTest2 = "test2:traefik:518845800f9e2bfb1f1f740ec24f074e\n"
)

func TestBasicAuthUsersFileReload(t *testing.T) {
	testCases := []struct {
		desc       string
		givenUsers []string
		content    string
		// steps are applied one after the other, each one being taken into account before the next one.
		steps      []func(t *testing.T, usersFile string)
		authorized map[string]string
		denied     map[string]string
	}{
		{
			desc:       "user added",
			content:    basicUserTest,
			steps:      []func(*testing.T, string){write(basicUserTest + basicUserTest2)},
			authorized: map[string]string{"test": "test", "test2": "test2"},
		},
		{
			desc:       "user removed",
			content:    basicUserTest + basicUserTest2,
			steps:      []func(*testing.T, string){write(basicUserTest)},
			authorized: map[string]string{"test": "test"},
			denied:     map[string]string{"test2": "test2"},
		},
		{
			desc:       "password changed",
			content:    basicUserTest2,
			steps:      []func(*testing.T, string){write(basicUserTest2Overridden)},
			authorized: map[string]string{"test2": "overridden"},
			denied:     map[string]string{"test2": "test2"},
		},
		{
			desc:       "file replaced, then edited in place",
			content:    basicUserTest,
			steps:      []func(*testing.T, string){replace(basicUserTest), write(basicUserTest2)},
			authorized: map[string]string{"test2": "test2"},
			denied:     map[string]string{"test": "test"},
		},
		{
			desc:       "file emptied",
			content:    basicUserTest,
			steps:      []func(*testing.T, string){write("")},
			denied:     map[string]string{"test": "test"},
			authorized: map[string]string{},
		},
		{
			desc:       "file emptied with given users",
			givenUsers: []string{basicUserTest2Overridden},
			content:    basicUserTest,
			steps:      []func(*testing.T, string){write("")},
			authorized: map[string]string{"test2": "overridden"},
			denied:     map[string]string{"test": "test"},
		},
		{
			desc:       "given users keep the priority",
			givenUsers: []string{basicUserTest2Overridden},
			content:    basicUserTest,
			steps:      []func(*testing.T, string){write(basicUserTest2)},
			authorized: map[string]string{"test2": "overridden"},
			denied:     map[string]string{"test": "test", "test2": "test2"},
		},
		{
			desc:       "malformed file, then fixed",
			content:    basicUserTest,
			steps:      []func(*testing.T, string){write("malformed"), write(basicUserTest2)},
			authorized: map[string]string{"test2": "test2"},
			denied:     map[string]string{"test": "test"},
		},
		{
			desc:       "file removed, then created",
			content:    basicUserTest,
			steps:      []func(*testing.T, string){remove, write(basicUserTest2)},
			authorized: map[string]string{"test2": "test2"},
			denied:     map[string]string{"test": "test"},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			usersFile := filepath.Join(t.TempDir(), "users")
			write(test.content)(t, usersFile)

			handler := newBasicWithFile(t, NewUsersWatcher(), usersFile, test.givenUsers)

			for i, step := range test.steps {
				if i > 0 {
					waitReload()
				}
				step(t, usersFile)
			}

			assert.EventuallyWithT(t, func(c *assert.CollectT) {
				for user, password := range test.authorized {
					assert.Equal(c, http.StatusOK, basicStatus(handler, user, password))
				}
				for user, password := range test.denied {
					assert.Equal(c, http.StatusUnauthorized, basicStatus(handler, user, password))
				}
			}, 5*time.Second, 20*time.Millisecond)
		})
	}
}

func TestBasicAuthUsersFileReloadKeepsUsersOnError(t *testing.T) {
	testCases := []struct {
		desc string
		step func(t *testing.T, usersFile string)
	}{
		{desc: "malformed file", step: write(basicUserTest2 + "malformed")},
		{desc: "file removed", step: remove},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			usersFile := filepath.Join(t.TempDir(), "users")
			write(basicUserTest)(t, usersFile)

			handler := newBasicWithFile(t, NewUsersWatcher(), usersFile, nil)

			test.step(t, usersFile)
			waitReload()

			assert.Equal(t, http.StatusOK, basicStatus(handler, "test", "test"))
			assert.Equal(t, http.StatusUnauthorized, basicStatus(handler, "test2", "test2"))
		})
	}
}

func TestBasicAuthUsersFileReloadDropsNotFoundSecret(t *testing.T) {
	usersFile := filepath.Join(t.TempDir(), "users")
	write(basicUserTest)(t, usersFile)

	ba := newBasicWithFile(t, NewUsersWatcher(), usersFile, nil).(*basicAuth)
	require.NotEmpty(t, ba.users.Load().notFoundSecret)

	write("")(t, usersFile)

	require.Eventually(t, func() bool { return len(ba.users.Load().secrets) == 0 }, 5*time.Second, 20*time.Millisecond)
	assert.Empty(t, ba.users.Load().notFoundSecret)
	assert.Equal(t, http.StatusUnauthorized, basicStatus(ba, "test", "test"))
}

// TestBasicAuthUsersFileReloadLinks reproduces the layout of a Kubernetes volume,
// where users -> ..data/users and ..data -> <version>.
func TestBasicAuthUsersFileReloadLinks(t *testing.T) {
	dir := t.TempDir()
	for version, content := range map[string]string{"v1": basicUserTest, "v2": basicUserTest2} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, version), 0o700))
		write(content)(t, filepath.Join(dir, version, "users"))
	}

	usersFile := filepath.Join(dir, "users")
	require.NoError(t, os.Symlink("v1", filepath.Join(dir, "..data")))
	require.NoError(t, os.Symlink(filepath.Join("..data", "users"), usersFile))

	handler := newBasicWithFile(t, NewUsersWatcher(), usersFile, nil)
	require.Equal(t, http.StatusOK, basicStatus(handler, "test", "test"))

	require.NoError(t, os.Symlink("v2", filepath.Join(dir, "..data_tmp")))
	require.NoError(t, os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")))
	requireBasicStatus(t, handler, "test2", "test2", http.StatusOK)
	requireBasicStatus(t, handler, "test", "test", http.StatusUnauthorized)

	require.NoError(t, os.Symlink("v1", filepath.Join(dir, "..data_tmp")))
	require.NoError(t, os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")))
	requireBasicStatus(t, handler, "test", "test", http.StatusOK)
	requireBasicStatus(t, handler, "test2", "test2", http.StatusUnauthorized)
}

func TestUsersWatcherSameFileThroughSeveralPaths(t *testing.T) {
	usersFile := filepath.Join(t.TempDir(), "users")
	write(basicUserTest)(t, usersFile)
	link := filepath.Join(t.TempDir(), "users")
	require.NoError(t, os.Symlink(usersFile, link))

	watcher := NewUsersWatcher()
	first := newBasicWithFile(t, watcher, usersFile, nil)
	second := newBasicWithFile(t, watcher, link, nil)

	write(basicUserTest2)(t, usersFile)

	for _, handler := range []http.Handler{first, second} {
		requireBasicStatus(t, handler, "test2", "test2", http.StatusOK)
		requireBasicStatus(t, handler, "test", "test", http.StatusUnauthorized)
	}
}

func TestUsersWatcherReloadsOnOverflow(t *testing.T) {
	dir := t.TempDir()
	for version, content := range map[string]string{"v1": basicUserTest, "v2": basicUserTest2} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, version), 0o700))
		write(content)(t, filepath.Join(dir, version, "users"))
	}

	current := filepath.Join(dir, "current")
	require.NoError(t, os.Symlink("v1", current))

	watcher := NewUsersWatcher()
	handler := newBasicWithFile(t, watcher, filepath.Join(current, "users"), nil)

	// Replacing a parent directory does not produce any event, which is equivalent to a dropped event.
	require.NoError(t, os.Symlink("v2", current+"_tmp"))
	require.NoError(t, os.Rename(current+"_tmp", current))
	waitReload()
	require.Equal(t, http.StatusUnauthorized, basicStatus(handler, "test2", "test2"))

	watcher.watcher.Errors <- fsnotify.ErrEventOverflow
	requireBasicStatus(t, handler, "test2", "test2", http.StatusOK)
}

func TestUsersWatcherShared(t *testing.T) {
	dir := t.TempDir()
	usersFile, otherFile := filepath.Join(dir, "users"), filepath.Join(dir, "other")
	write(basicUserTest)(t, usersFile)
	write(basicUserTest)(t, otherFile)

	watcher := NewUsersWatcher()
	first := newBasicWithFile(t, watcher, usersFile, nil)
	second := newBasicWithFile(t, watcher, usersFile, nil)
	other := newBasicWithFile(t, watcher, otherFile, nil)

	write(basicUserTest2)(t, usersFile)

	requireBasicStatus(t, first, "test2", "test2", http.StatusOK)
	requireBasicStatus(t, second, "test2", "test2", http.StatusOK)
	assert.Equal(t, http.StatusUnauthorized, basicStatus(other, "test2", "test2"))
}

func TestUsersWatcherStopsWithContext(t *testing.T) {
	usersFile := filepath.Join(t.TempDir(), "users")
	write(basicUserTest)(t, usersFile)

	ctx, cancel := context.WithCancel(t.Context())
	watcher := NewUsersWatcher()
	require.NoError(t, watcher.watch(ctx, usersFile, func() {}))

	cancel()

	assert.Eventually(t, func() bool {
		_, ok := <-watcher.watcher.Events
		return !ok
	}, 5*time.Second, 20*time.Millisecond)
}

func TestBasicAuthUsersFileReloadConcurrentRequests(t *testing.T) {
	usersFile := filepath.Join(t.TempDir(), "users")
	write(basicUserTest)(t, usersFile)

	handler := newBasicWithFile(t, NewUsersWatcher(), usersFile, nil)

	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for ctx.Err() == nil {
				assert.Equal(t, http.StatusOK, basicStatus(handler, "test", "test"))
			}
		})
	}

	// The file is replaced atomically, so the test user must never be denied.
	for i := range 4 {
		content := basicUserTest
		if i%2 == 0 {
			content += basicUserTest2
		}
		replace(content)(t, usersFile)
		waitReload()
	}

	cancel()
	wg.Wait()
}

func TestDigestAuthUsersFileReload(t *testing.T) {
	usersFile := filepath.Join(t.TempDir(), "users")
	write(digestUserTest)(t, usersFile)

	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	handler, err := NewDigest(t.Context(), next, dynamic.DigestAuth{UsersFile: usersFile}, NewUsersWatcher(), "authName")
	require.NoError(t, err)

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	// The nonce obtained before the reload must still be accepted after it.
	client := newDigestRequest("test", "test", http.DefaultClient)
	parts, err := client.makeParts(testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil))
	require.NoError(t, err)

	write(digestUserTest+digestUserTest2)(t, usersFile)

	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		res, err := newDigestRequest("test2", "test2", http.DefaultClient).Do(testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil))
		if assert.NoError(c, err) {
			assert.NoError(c, res.Body.Close())
			assert.Equal(c, http.StatusOK, res.StatusCode)
		}
	}, 5*time.Second, 20*time.Millisecond)

	req := testhelpers.MustNewRequest(http.MethodGet, ts.URL, nil)
	req.Header.Set(authorization, client.makeAuthorization(req, parts))
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	assert.Equal(t, http.StatusOK, res.StatusCode)
}

func newBasicWithFile(t *testing.T, watcher *UsersWatcher, usersFile string, users []string) http.Handler {
	t.Helper()

	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	handler, err := NewBasic(t.Context(), next, dynamic.BasicAuth{UsersFile: usersFile, Users: users}, watcher, "authName")
	require.NoError(t, err)

	return handler
}

func basicStatus(handler http.Handler, user, password string) int {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetBasicAuth(user, password)

	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)

	return rw.Code
}

func requireBasicStatus(t *testing.T, handler http.Handler, user, password string, expected int) {
	t.Helper()

	require.Eventually(t, func() bool {
		return basicStatus(handler, user, password) == expected
	}, 5*time.Second, 20*time.Millisecond)
}

func waitReload() {
	time.Sleep(3 * usersFileDebounce)
}

func write(content string) func(t *testing.T, usersFile string) {
	return func(t *testing.T, usersFile string) {
		t.Helper()
		require.NoError(t, os.WriteFile(usersFile, []byte(content), 0o600))
	}
}

func replace(content string) func(t *testing.T, usersFile string) {
	return func(t *testing.T, usersFile string) {
		t.Helper()
		write(content)(t, usersFile+".tmp")
		require.NoError(t, os.Rename(usersFile+".tmp", usersFile))
	}
}

func remove(t *testing.T, usersFile string) {
	t.Helper()
	require.NoError(t, os.Remove(usersFile))
}

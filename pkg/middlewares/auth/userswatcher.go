package auth

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/safe"
)

// usersFileDebounce leaves time for a file being rewritten to be complete before it is read,
// and groups the events of a single change.
const usersFileDebounce = 100 * time.Millisecond

// UsersWatcher notifies the authentication middlewares of the changes made to their users files.
//
// It is shared by all auth middlewares of a configuration because a middleware is built for each router
// of each entry point which could grow to a large number in complex setups.
type UsersWatcher struct {
	mu        sync.Mutex
	watcher   *fsnotify.Watcher
	callbacks []func()
}

func NewUsersWatcher() *UsersWatcher {
	return &UsersWatcher{}
}

// watch calls onEvent when the given file may have changed.
//
// The context of the first call bounds the lifetime of the watcher,
// so all the calls must be made with contexts sharing the same cancellation.
func (w *UsersWatcher) watch(ctx context.Context, fileName string, onEvent func()) error {
	watcher, err := w.start(ctx)
	if err != nil {
		return err
	}

	// The directory is watched to be notified when the file is replaced,
	// and the file is watched to be notified when it is a link to a file of another directory.
	// The lock must not be held here: on Windows, adding a watch waits for the pending events to be consumed.
	for _, item := range []string{filepath.Dir(fileName), fileName} {
		if err := watcher.Add(item); err != nil {
			return fmt.Errorf("adding file watcher for %s: %w", item, err)
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.callbacks = append(w.callbacks, onEvent)

	return nil
}

func (w *UsersWatcher) start(ctx context.Context) (*fsnotify.Watcher, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.watcher != nil {
		return w.watcher, nil
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("creating file watcher: %w", err)
	}

	w.watcher = watcher
	safe.Go(func() { w.listen(ctx, watcher) })

	return watcher, nil
}

func (w *UsersWatcher) listen(ctx context.Context, watcher *fsnotify.Watcher) {
	defer watcher.Close()

	var debounce <-chan time.Time

	for {
		select {
		case <-ctx.Done():
			return

		case _, ok := <-watcher.Events:
			if !ok {
				return
			}

			// The timer is not reset by the next events, otherwise a busy directory would prevent any reload.
			if debounce == nil {
				debounce = time.After(usersFileDebounce)
			}

		case <-debounce:
			debounce = nil
			w.notify()

		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}

			log.Ctx(ctx).Error().Err(err).Msg("Users file watcher error")

			// The dropped events may be about a users file.
			if errors.Is(err, fsnotify.ErrEventOverflow) && debounce == nil {
				debounce = time.After(usersFileDebounce)
			}
		}
	}
}

// notify calls all callbacks, whatever the file of the event is.
//
// The path of an event does not always allow us to find the relevant users file:
// replacing the target of a link (e.g. ..data in a Kubernetes volume) does not produce any event on the link,
// and a file watched through several paths only produces events for one of them.
func (w *UsersWatcher) notify() {
	w.mu.Lock()
	callbacks := slices.Clone(w.callbacks)
	w.mu.Unlock()

	for _, onEvent := range callbacks {
		onEvent()
	}
}

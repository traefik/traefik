package auth

import (
	"context"
	"maps"
	"sync"

	"github.com/rs/zerolog"
)

// usersLoader loads users for an authentication middleware and keeps them up to date with the users file.
type usersLoader struct {
	fileName string
	users    []string
	parser   UserParser
	// onUpdate is called with the new users each time they change.
	onUpdate func(users map[string]string)

	mu      sync.Mutex
	current map[string]string
	lastErr string
}

// watch reloads the users when the users file changes.
// A failure is not returned, because the middleware is still able to work with the users already loaded.
func (l *usersLoader) watch(ctx context.Context, logger *zerolog.Logger, watcher *UsersWatcher) {
	if watcher == nil || l.fileName == "" {
		return
	}

	if err := watcher.watch(ctx, l.fileName, func() { l.reload(logger) }); err != nil {
		logger.Warn().Err(err).Msg("Unable to watch the users file, its changes will not be taken into account")
		return
	}

	// The file may have changed between the initial load and the start of the watch.
	l.reload(logger)
}

// load loads the users for the first time.
func (l *usersLoader) load() (map[string]string, error) {
	users, err := getUsers(l.fileName, l.users, l.parser)
	if err != nil {
		return nil, err
	}

	l.current = users
	return users, nil
}

// reload keeps the previous users on error, to not lock everyone out because of a mistake in the file.
func (l *usersLoader) reload(logger *zerolog.Logger) {
	l.mu.Lock()
	defer l.mu.Unlock()

	users, err := getUsers(l.fileName, l.users, l.parser)
	if err != nil {
		// Any event in the watched directories triggers a reload, so the same error is only logged once.
		if err.Error() != l.lastErr {
			logger.Error().Err(err).Msg("Unable to reload the users file, keeping the previous users")
		}
		l.lastErr = err.Error()
		return
	}
	l.lastErr = ""

	if maps.Equal(users, l.current) {
		return
	}

	l.current = users
	l.onUpdate(users)
	logger.Info().Str("usersFile", l.fileName).Msg("Users file reloaded")
}

package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	goauth "github.com/abbot/go-http-auth"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares"
	"github.com/traefik/traefik/v3/pkg/middlewares/accesslog"
	"github.com/traefik/traefik/v3/pkg/middlewares/observability"
	"golang.org/x/sync/singleflight"
)

const (
	typeNameBasic     = "BasicAuth"
	maxPasswordLength = 1024
)

type basicAuth struct {
	next         http.Handler
	auth         *goauth.BasicAuth
	users        atomic.Pointer[basicUsers]
	headerField  string
	removeHeader bool
	name         string

	checkSecret       func(password, secret string) bool
	singleflightGroup *singleflight.Group
}

// basicUsers holds the users with the secret derived from them, so that both are always replaced together.
type basicUsers struct {
	secrets        map[string]string
	notFoundSecret string
}

// NewBasic creates a basicAuth middleware.
// The changes made to the users file are not taken into account when usersWatcher is nil.
func NewBasic(ctx context.Context, next http.Handler, authConfig dynamic.BasicAuth, usersWatcher *UsersWatcher, name string) (http.Handler, error) {
	logger := middlewares.GetLogger(ctx, name, typeNameBasic)
	logger.Debug().Msg("Creating middleware")

	ba := &basicAuth{
		next:              next,
		headerField:       authConfig.HeaderField,
		removeHeader:      authConfig.RemoveHeader,
		name:              name,
		checkSecret:       goauth.CheckSecret,
		singleflightGroup: new(singleflight.Group),
	}

	loader := &usersLoader{
		fileName: authConfig.UsersFile,
		users:    authConfig.Users,
		parser:   basicUserParser,
		onUpdate: ba.setUsers,
	}

	users, err := loader.load()
	if err != nil {
		return nil, err
	}

	if len(users) == 0 {
		return nil, fmt.Errorf("no users found in %s", authConfig.UsersFile)
	}

	ba.setUsers(users)

	realm := defaultRealm
	if len(authConfig.Realm) > 0 {
		realm = authConfig.Realm
	}

	ba.auth = &goauth.BasicAuth{Realm: realm}

	loader.watch(ctx, logger, usersWatcher)

	return ba, nil
}

func (b *basicAuth) GetTracingInformation() (string, string) {
	return b.name, typeNameBasic
}

func (b *basicAuth) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	logger := middlewares.GetLogger(req.Context(), b.name, typeNameBasic)

	user, password, ok := req.BasicAuth()
	var authenticated bool
	if ok && len(password) <= maxPasswordLength {
		authenticated = b.checkPassword(user, password)
	}

	logData := accesslog.GetLogData(req)
	if logData != nil {
		logData.Core[accesslog.ClientUsername] = user
	}

	if !authenticated {
		logger.Debug().Msg("Authentication failed")
		observability.SetStatusErrorf(req.Context(), "Authentication failed")

		b.auth.RequireAuth(rw, req)
		return
	}

	logger.Debug().Msg("Authentication succeeded")
	req.URL.User = url.User(user)

	if b.headerField != "" {
		// Note: the header names aliasing the header field (e.g. X_Auth_User) are not handled here,
		// as the aliasHeadersStrategy entry point option is expected to be enabled to prevent header spoofing.
		// TODO Deprecated we should add the header with canonical key.
		req.Header.Del(b.headerField)
		req.Header[b.headerField] = []string{user}
	}

	if b.removeHeader {
		logger.Debug().Msg("Removing authorization header")
		req.Header.Del(authorizationHeader)
	}
	b.next.ServeHTTP(rw, req)
}

func (b *basicAuth) setUsers(users map[string]string) {
	// To prevent timing attacks, we need to compute a hash even if the user is not found.
	// We assume it to be safe only when the users hashes are all from the same algorithm,
	// so we can pick the first one as a random hash to compute.
	// When the users file has been emptied, there is no user left to protect from enumeration.
	var notFoundSecret string
	if len(users) > 0 {
		notFoundSecret = slices.Collect(maps.Values(users))[0]
	}

	b.users.Store(&basicUsers{secrets: users, notFoundSecret: notFoundSecret})
}

func (b *basicAuth) checkPassword(user, password string) bool {
	// The users are loaded only once, as they can be replaced at any time.
	users := b.users.Load()
	secret := users.secrets[user]

	match, _, _ := b.singleflightGroup.Do(singleflightKey(user, password), func() (any, error) {
		if secret == "" {
			_ = b.checkSecret(password, users.notFoundSecret)
			return false, nil
		}

		return b.checkSecret(password, secret), nil
	})

	return match.(bool)
}

// singleflightKey returns the deduplication key for a credential pair.
// Keying on the stored secret leaks user existence; dropping the user hands one user's verdict
// to another (GHSA-6765-c87h-8mrf). The length prefix keeps the key unambiguous without relying
// on the caller to reject a user containing a colon.
func singleflightKey(user, password string) string {
	return strconv.Itoa(len(user)) + ":" + user + ":" + password
}

func basicUserParser(user string) (string, string, error) {
	split := strings.Split(user, ":")
	if len(split) != 2 {
		// The user is not part of the error, as it may come from a secret.
		return "", "", errors.New("expected user:hash format")
	}
	return split[0], split[1], nil
}

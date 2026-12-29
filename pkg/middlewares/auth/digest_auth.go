package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	goauth "github.com/abbot/go-http-auth"
	"github.com/traefik/traefik/v3/pkg/config/dynamic"
	"github.com/traefik/traefik/v3/pkg/middlewares"
	"github.com/traefik/traefik/v3/pkg/middlewares/accesslog"
	"github.com/traefik/traefik/v3/pkg/middlewares/observability"
)

const (
	typeNameDigest = "digestAuth"
)

type digestAuth struct {
	next         http.Handler
	auth         *goauth.DigestAuth
	users        atomic.Pointer[map[string]string]
	headerField  string
	removeHeader bool
	name         string
}

// NewDigest creates a digest auth middleware.
// The changes made to the users file are not taken into account when usersWatcher is nil.
func NewDigest(ctx context.Context, next http.Handler, authConfig dynamic.DigestAuth, usersWatcher *UsersWatcher, name string) (http.Handler, error) {
	logger := middlewares.GetLogger(ctx, name, typeNameDigest)
	logger.Debug().Msg("Creating middleware")

	da := &digestAuth{
		next:         next,
		headerField:  authConfig.HeaderField,
		removeHeader: authConfig.RemoveHeader,
		name:         name,
	}

	loader := &usersLoader{
		fileName: authConfig.UsersFile,
		users:    authConfig.Users,
		parser:   digestUserParser,
		onUpdate: da.setUsers,
	}

	users, err := loader.load()
	if err != nil {
		return nil, err
	}
	da.setUsers(users)

	realm := defaultRealm
	if len(authConfig.Realm) > 0 {
		realm = authConfig.Realm
	}
	da.auth = goauth.NewDigestAuthenticator(realm, da.secretDigest)

	loader.watch(ctx, logger, usersWatcher)

	return da, nil
}

func (d *digestAuth) GetTracingInformation() (string, string) {
	return d.name, typeNameDigest
}

func (d *digestAuth) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	logger := middlewares.GetLogger(req.Context(), d.name, typeNameDigest)

	username, authinfo := d.auth.CheckAuth(req)
	if username == "" {
		headerField := d.headerField
		if d.headerField == "" {
			headerField = "Authorization"
		}

		auth := goauth.DigestAuthParams(req.Header.Get(headerField))
		if auth["username"] != "" {
			logData := accesslog.GetLogData(req)
			if logData != nil {
				logData.Core[accesslog.ClientUsername] = auth["username"]
			}
		}

		if authinfo != nil && *authinfo == "stale" {
			logger.Debug().Msg("Digest authentication failed, possibly because out of order requests")
			observability.SetStatusErrorf(req.Context(), "Digest authentication failed, possibly because out of order requests")
			d.auth.RequireAuthStale(rw, req)
			return
		}

		logger.Debug().Msg("Digest authentication failed")
		observability.SetStatusErrorf(req.Context(), "Digest authentication failed")
		d.auth.RequireAuth(rw, req)
		return
	}

	logger.Debug().Msg("Digest authentication succeeded")
	req.URL.User = url.User(username)

	logData := accesslog.GetLogData(req)
	if logData != nil {
		logData.Core[accesslog.ClientUsername] = username
	}

	if d.headerField != "" {
		// Note: the header names aliasing the header field (e.g. X_Auth_User) are not handled here,
		// as the aliasHeadersStrategy entry point option is expected to be enabled to prevent header spoofing.
		// TODO Deprecated we should add the header with canonical key.
		req.Header.Del(d.headerField)
		req.Header[d.headerField] = []string{username}
	}

	if d.removeHeader {
		logger.Debug().Msg("Removing the Authorization header")
		req.Header.Del(authorizationHeader)
	}
	d.next.ServeHTTP(rw, req)
}

func (d *digestAuth) setUsers(users map[string]string) {
	d.users.Store(&users)
}

func (d *digestAuth) secretDigest(user, realm string) string {
	return (*d.users.Load())[user+":"+realm]
}

func digestUserParser(user string) (string, string, error) {
	split := strings.Split(user, ":")
	if len(split) != 3 {
		// The user is not part of the error, as it may come from a secret.
		return "", "", errors.New("expected user:realm:hash format")
	}
	return split[0] + ":" + split[1], split[2], nil
}

package webauth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jmurray2011/authkit"
	"github.com/jmurray2011/authkit/httpauth"
	"github.com/jmurray2011/authkit/oidc"
	"github.com/jmurray2011/authkit/pgstore"
	"github.com/jmurray2011/authkit/signin"
)

// Auth is sign-in ready to serve.
type Auth struct {
	// Handler serves the sign-in routes under /auth and checks sessions
	// and permissions.
	Handler *httpauth.Handler
	// SignInPath is where the sign-in button sends the browser.
	SignInPath string

	store *pgstore.Store
	pool  *pgxpool.Pool
	stop  context.CancelFunc
}

// Email is the signed-in person's address, for the page and for the
// record of who started a job.
func (a *Auth) Email(ctx context.Context, s signin.Session) string {
	m, err := a.store.Member(ctx, s.OrgID, s.UserID)
	if err != nil {
		return string(s.UserID)
	}
	return m.User.Email
}

// Close stops the sweeper and closes the database pool.
func (a *Auth) Close() {
	a.stop()
	a.pool.Close()
}

// providers is the one connection the config names.
type providers map[authkit.ConnectionID]httpauth.Provider

func (p providers) Provider(_ context.Context, conn authkit.ConnectionID) (httpauth.Provider, error) {
	if pr, ok := p[conn]; ok {
		return pr, nil
	}
	return nil, fmt.Errorf("no sign-in connection %q", conn)
}

// sweepEvery is how often expired sessions and pending sign-ins are deleted.
const sweepEvery = 15 * time.Minute

// Open connects to the database, brings its schema up to date, writes the
// org and connection the config describes, and reaches the identity
// provider.
func Open(ctx context.Context, cfg *Config, log *slog.Logger) (*Auth, error) {
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	fail := func(err error) (*Auth, error) {
		pool.Close()
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		return fail(fmt.Errorf("database: %w", err))
	}
	if err := pgstore.Migrate(ctx, pool); err != nil {
		return fail(fmt.Errorf("database: migrate: %w", err))
	}
	st := pgstore.New(pool)
	if err := st.PutOrg(ctx, cfg.org()); err != nil {
		return fail(fmt.Errorf("database: org: %w", err))
	}
	if err := st.PutConnection(ctx, cfg.connection()); err != nil {
		return fail(fmt.Errorf("database: connection: %w", err))
	}

	secret, err := cfg.clientSecret()
	if err != nil {
		return fail(err)
	}
	conn, err := oidc.New(ctx, oidc.Config{
		ConnectionID:          authkit.ConnectionID(cfg.OIDC.ID),
		Issuer:                cfg.OIDC.Issuer,
		ClientID:              cfg.OIDC.ClientID,
		ClientSecret:          secret,
		RedirectURL:           cfg.CallbackURL(),
		PostLogoutRedirectURL: cfg.Origin() + "/",
		EmailVerifiedClaim:    cfg.OIDC.EmailVerifiedClaim,
		TrustEmail:            cfg.OIDC.TrustEmail,
	})
	if err != nil {
		return fail(fmt.Errorf("oidc: %w", err))
	}

	email := func(ctx context.Context, org authkit.OrgID, user authkit.UserID) (string, error) {
		m, err := st.Member(ctx, org, user)
		return m.User.Email, err
	}
	h, err := httpauth.New(httpauth.Config{
		SignIn:     &signin.Service{Store: st, Sessions: st, Members: st, TTL: cfg.sessionTTL()},
		Sessions:   st,
		State:      st,
		Providers:  providers{authkit.ConnectionID(cfg.OIDC.ID): conn},
		Authorizer: NewAuthorizer(st, email, cfg.Operators),
		Roles:      Roles,
		IdleTTL:    cfg.idleTTL(),
		OnError: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Warn("sign-in failed", "error", err, "remote", r.RemoteAddr)
			http.Error(w, "Sign-in failed. Ask an operator to check the server's log.", http.StatusForbidden)
		},
	})
	if err != nil {
		return fail(err)
	}

	sweepCtx, stop := context.WithCancel(context.Background())
	go func() {
		t := time.NewTicker(sweepEvery)
		defer t.Stop()
		for {
			select {
			case <-sweepCtx.Done():
				return
			case <-t.C:
				if err := st.DeleteExpired(sweepCtx); err != nil {
					log.Warn("delete expired sessions", "error", err)
				}
			}
		}
	}()
	return &Auth{Handler: h, SignInPath: cfg.SignInPath(), store: st, pool: pool, stop: stop}, nil
}

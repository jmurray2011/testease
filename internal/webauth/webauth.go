// Package webauth signs people in to the shared web interface with authkit:
// single sign-on through the team's OpenID Connect provider, users and
// sessions kept in PostgreSQL by pgstore, and permissions from authkit's
// roles.
//
// Everyone in the org's verified domains who signs in is a viewer: they read
// records. The people the config names as operators may also judge records
// and start and stop runs, which spend the server's credentials and touch
// real machines. Operators are named in the config rather than granted in
// the database so that who can start runs is written down where the server
// is deployed, and changes with it.
package webauth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jmurray2011/authkit"
)

// Permissions the web interface checks.
const (
	// Read is reading records, scenarios and jobs.
	Read authkit.Permission = "testease:read"
	// Judge is judging a record, which writes a verdict beside it.
	Judge authkit.Permission = "testease:judge"
	// Start is starting and stopping runs and doctors.
	Start authkit.Permission = "testease:start"
)

// Roles.
const (
	RoleViewer   authkit.RoleID = "viewer"
	RoleOperator authkit.RoleID = "operator"
)

// Roles is what each role may do.
var Roles = []authkit.Role{
	{ID: RoleViewer, Name: "Viewer", Permissions: []authkit.Permission{Read}},
	{ID: RoleOperator, Name: "Operator", Permissions: []authkit.Permission{Read, Judge, Start}},
}

// operatorsGroup is the group the config's operators are put in when their
// permissions are worked out. It is not stored: no identity provider or
// SCIM client can name a group with this ID, so nobody joins it any other
// way.
const operatorsGroup authkit.GroupID = "testease:config-operators"

// Config is the auth file testease serve --auth reads.
type Config struct {
	// PublicURL is the address people open, such as
	// https://testease.example.com. Sign-in callbacks are under it.
	PublicURL string `yaml:"public_url"`
	// DatabaseURL is the PostgreSQL connection string. The environment's
	// TESTEASE_DATABASE_URL is used when it is empty, so the password need
	// not sit in this file.
	DatabaseURL string `yaml:"database_url"`

	Org struct {
		// ID names the org in the database; it can be any stable word.
		ID string `yaml:"id"`
		// Domains are the email domains whose people may sign in.
		Domains []string `yaml:"domains"`
	} `yaml:"org"`

	OIDC struct {
		// ID names the connection; it appears in the sign-in URL.
		ID       string `yaml:"id"`
		Issuer   string `yaml:"issuer"`
		ClientID string `yaml:"client_id"`
		// ClientSecretFile holds the client secret, so the secret is not
		// in this file. TESTEASE_OIDC_CLIENT_SECRET is used when it is
		// empty.
		ClientSecretFile   string `yaml:"client_secret_file"`
		EmailVerifiedClaim string `yaml:"email_verified_claim"`
		TrustEmail         bool   `yaml:"trust_email"`
	} `yaml:"oidc"`

	// Operators are the email addresses that may judge and start runs.
	Operators []string `yaml:"operators"`

	// SessionHours is how long a sign-in lasts; IdleMinutes ends one left
	// unused. Zero means 12 hours and 60 minutes.
	SessionHours int `yaml:"session_hours"`
	IdleMinutes  int `yaml:"idle_minutes"`
}

// LoadConfig reads and checks an auth file.
func LoadConfig(path string) (*Config, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read auth file: %w", err)
	}
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(body)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("auth file %s: %w", path, err)
	}
	if c.DatabaseURL == "" {
		c.DatabaseURL = os.Getenv("TESTEASE_DATABASE_URL")
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("auth file %s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) check() error {
	u, err := url.Parse(c.PublicURL)
	switch {
	case c.PublicURL == "" || err != nil || u.Host == "":
		return errors.New("public_url must be the address people open, such as https://testease.example.com")
	case u.Scheme != "https" && !loopbackHost(u.Hostname()):
		return errors.New("public_url must use https: sign-in cookies are sent over HTTPS only")
	case u.Path != "" && u.Path != "/":
		return errors.New("public_url must not have a path: serve testease at the root of its host")
	case c.DatabaseURL == "":
		return errors.New("database_url is required, or TESTEASE_DATABASE_URL: users and sessions are kept in PostgreSQL")
	case c.Org.ID == "":
		return errors.New("org.id is required")
	case len(c.Org.Domains) == 0:
		return errors.New("org.domains must list the email domains whose people may sign in")
	case c.OIDC.ID == "" || c.OIDC.Issuer == "" || c.OIDC.ClientID == "":
		return errors.New("oidc needs id, issuer and client_id")
	}
	for _, op := range c.Operators {
		if !strings.Contains(op, "@") {
			return fmt.Errorf("operator %q is not an email address", op)
		}
	}
	return nil
}

func loopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// Origin is PublicURL without a trailing slash.
func (c *Config) Origin() string { return strings.TrimSuffix(c.PublicURL, "/") }

// CallbackURL is the redirect URL to register with the provider.
func (c *Config) CallbackURL() string {
	return c.Origin() + "/auth/sso/" + c.OIDC.ID + "/callback"
}

// SignInPath is where the sign-in button sends the browser.
func (c *Config) SignInPath() string { return "/auth/sso/" + url.PathEscape(c.OIDC.ID) }

func (c *Config) sessionTTL() time.Duration {
	if c.SessionHours > 0 {
		return time.Duration(c.SessionHours) * time.Hour
	}
	return 12 * time.Hour
}

func (c *Config) idleTTL() time.Duration {
	if c.IdleMinutes > 0 {
		return time.Duration(c.IdleMinutes) * time.Minute
	}
	return time.Hour
}

func (c *Config) clientSecret() (string, error) {
	if c.OIDC.ClientSecretFile == "" {
		return os.Getenv("TESTEASE_OIDC_CLIENT_SECRET"), nil
	}
	b, err := os.ReadFile(c.OIDC.ClientSecretFile)
	if err != nil {
		return "", fmt.Errorf("read oidc client secret: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// org and connection are what the config puts in the store at startup.
func (c *Config) org() authkit.Org {
	return authkit.Org{ID: authkit.OrgID(c.Org.ID), Domains: c.Org.Domains, Policy: authkit.Policy{RequireSSO: true}}
}

func (c *Config) connection() authkit.Connection {
	return authkit.Connection{
		ID: authkit.ConnectionID(c.OIDC.ID), OrgID: authkit.OrgID(c.Org.ID),
		JIT: authkit.JIT{Enabled: true, DefaultRole: RoleViewer},
	}
}

// Authorizer is what permission checks read from the store.
type Authorizer interface {
	Bindings(ctx context.Context, org authkit.OrgID) ([]authkit.RoleBinding, error)
	Principal(ctx context.Context, org authkit.OrgID, user authkit.UserID) (authkit.Principal, error)
}

// Emails finds a user's email address.
type Emails func(ctx context.Context, org authkit.OrgID, user authkit.UserID) (string, error)

// NewAuthorizer adds operators, named by email, to what the store grants.
func NewAuthorizer(store Authorizer, email Emails, operators []string) Authorizer {
	return configAuthorizer{store: store, email: email, operators: operators}
}

type configAuthorizer struct {
	store     Authorizer
	email     Emails
	operators []string
}

func (a configAuthorizer) isOperator(email string) bool {
	return slices.ContainsFunc(a.operators, func(op string) bool { return strings.EqualFold(op, email) })
}

func (a configAuthorizer) Bindings(ctx context.Context, org authkit.OrgID) ([]authkit.RoleBinding, error) {
	b, err := a.store.Bindings(ctx, org)
	if err != nil {
		return nil, err
	}
	return append(b, authkit.RoleBinding{OrgID: org, RoleID: RoleOperator, GroupID: operatorsGroup}), nil
}

func (a configAuthorizer) Principal(ctx context.Context, org authkit.OrgID, user authkit.UserID) (authkit.Principal, error) {
	p, err := a.store.Principal(ctx, org, user)
	if err != nil {
		return p, err
	}
	// A group of this ID from the store is not the config's: drop it.
	p.Groups = slices.DeleteFunc(p.Groups, func(g authkit.GroupID) bool { return g == operatorsGroup })
	if email, err := a.email(ctx, org, user); err == nil && a.isOperator(email) {
		p.Groups = append(p.Groups, operatorsGroup)
	}
	return p, nil
}

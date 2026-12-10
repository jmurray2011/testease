package webauth

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmurray2011/authkit"
)

const good = `public_url: https://testease.example.com
database_url: postgres://u@db/testease
org: {id: team, domains: [example.com]}
oidc: {id: entra, issuer: https://login.example.com/v2.0, client_id: abc}
operators: [olga@example.com]
`

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "auth.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAnAuthFileSaysWhereSignInComesBack(t *testing.T) {
	c, err := LoadConfig(write(t, good))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.CallbackURL(); got != "https://testease.example.com/auth/sso/entra/callback" {
		t.Errorf("callback = %s", got)
	}
	if c.org().Policy.RequireSSO != true || c.connection().JIT.DefaultRole != RoleViewer {
		t.Errorf("org %+v, connection %+v", c.org(), c.connection())
	}
}

func TestAnAuthFileThatCannotWorkIsRefused(t *testing.T) {
	t.Setenv("TESTEASE_DATABASE_URL", "")
	for name, body := range map[string]string{
		"plain http":      strings.Replace(good, "https://testease", "http://testease", 1),
		"a path":          strings.Replace(good, "example.com\n", "example.com/testease\n", 1),
		"no database":     strings.Replace(good, "database_url: postgres://u@db/testease\n", "", 1),
		"no domains":      strings.Replace(good, "domains: [example.com]", "domains: []", 1),
		"a misspelt key":  good + "operater: [x@example.com]\n",
		"not an operator": strings.Replace(good, "olga@example.com", "olga", 1),
	} {
		if _, err := LoadConfig(write(t, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheDatabaseURLCanComeFromTheEnvironment(t *testing.T) {
	t.Setenv("TESTEASE_DATABASE_URL", "postgres://env@db/x")
	c, err := LoadConfig(write(t, strings.Replace(good, "database_url: postgres://u@db/testease\n", "", 1)))
	if err != nil || c.DatabaseURL != "postgres://env@db/x" {
		t.Errorf("%v, %v", c, err)
	}
}

type fakeStore struct{ groups []authkit.GroupID }

func (f fakeStore) Bindings(context.Context, authkit.OrgID) ([]authkit.RoleBinding, error) {
	return []authkit.RoleBinding{{OrgID: "team", RoleID: RoleViewer, UserID: "ann"}, {OrgID: "team", RoleID: RoleViewer, UserID: "olga"}}, nil
}

func (f fakeStore) Principal(_ context.Context, org authkit.OrgID, user authkit.UserID) (authkit.Principal, error) {
	return authkit.Principal{OrgID: org, UserID: user, Groups: f.groups}, nil
}

func TestOnlyTheNamedOperatorsMayStartRuns(t *testing.T) {
	ctx := context.Background()
	emails := func(_ context.Context, _ authkit.OrgID, u authkit.UserID) (string, error) {
		return string(u) + "@Example.com", nil
	}
	// A group from the store that borrows the config's group ID grants
	// nothing.
	a := NewAuthorizer(fakeStore{groups: []authkit.GroupID{operatorsGroup}}, emails, []string{"olga@example.com"})
	perms := func(user authkit.UserID) authkit.PermissionSet {
		b, _ := a.Bindings(ctx, "team")
		p, _ := a.Principal(ctx, "team", user)
		return authkit.Permissions(p, Roles, b)
	}
	if p := perms("ann"); !p.Has(Read) || p.Has(Start) || p.Has(Judge) {
		t.Errorf("ann = %v", p)
	}
	if p := perms("olga"); !p.Has(Start) || !p.Has(Judge) {
		t.Errorf("olga = %v", p)
	}
}

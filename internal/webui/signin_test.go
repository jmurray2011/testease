package webui

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jmurray2011/authkit"
	"github.com/jmurray2011/authkit/httpauth"
	"github.com/jmurray2011/authkit/memstore"
	"github.com/jmurray2011/authkit/signin"

	"github.com/jmurray2011/testease/internal/library"
	"github.com/jmurray2011/testease/internal/webauth"
)

// On a shared server, nothing is read without signing in, a viewer reads
// and only an operator named in the config judges or starts runs.

const conn authkit.ConnectionID = "idp"

// fakeIdP signs in whoever it is told to, at once.
type fakeIdP struct{ email *string }

func (f fakeIdP) Start(context.Context) (string, []byte, error) {
	return "/auth/sso/" + string(conn) + "/callback", []byte("state"), nil
}

func (f fakeIdP) Complete(_ context.Context, _ []byte, _ *http.Request) (authkit.Assertion, error) {
	return authkit.Assertion{ConnectionID: conn, Subject: *f.email, Email: *f.email, EmailVerified: true}, nil
}

type oneProvider struct{ p httpauth.Provider }

func (o oneProvider) Provider(context.Context, authkit.ConnectionID) (httpauth.Provider, error) {
	return o.p, nil
}

// shared is a server people sign in to, and a function that signs a new
// browser in as email.
func shared(t *testing.T) (*httptest.Server, func(email string) *http.Client) {
	t.Helper()
	runs := t.TempDir()
	installCheck(t, runs)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	st := &memstore.Store{}
	st.PutOrg(authkit.Org{ID: "team", Domains: []string{"example.com"}, Policy: authkit.Policy{RequireSSO: true}})
	st.PutConnection(authkit.Connection{ID: conn, OrgID: "team", JIT: authkit.JIT{Enabled: true, DefaultRole: webauth.RoleViewer}})
	email := func(ctx context.Context, org authkit.OrgID, user authkit.UserID) (string, error) {
		m, err := st.Member(ctx, org, user)
		return m.User.Email, err
	}
	who := new(string)
	h, err := httpauth.New(httpauth.Config{
		SignIn:     &signin.Service{Store: st, Sessions: st, Members: st},
		Sessions:   st,
		State:      st,
		Providers:  oneProvider{fakeIdP{who}},
		Authorizer: webauth.NewAuthorizer(st, email, []string{"Olga@Example.com"}),
		Roles:      webauth.Roles,
	})
	if err != nil {
		t.Fatal(err)
	}
	lib, err := library.New("s3://team", &library.Folder{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{RunsDir: runs, Testease: self, Library: lib, SignIn: &SignIn{
		Handler: h, Path: "/auth/sso/" + string(conn),
		Email: func(ctx context.Context, sess signin.Session) string {
			e, _ := email(ctx, sess.OrgID, sess.UserID)
			return e
		},
	}}
	ts := httptest.NewTLSServer(s.Handler())
	t.Cleanup(ts.Close)

	signIn := func(address string) *http.Client {
		jar, _ := cookiejar.New(nil)
		c := ts.Client()
		c.Jar = jar
		*who = address
		res, err := c.Get(ts.URL + "/auth/sso/" + string(conn))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return c
	}
	return ts, signIn
}

func call(t *testing.T, c *http.Client, method, url, body string) int {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if method == http.MethodPost {
		req.Header.Set(changeHeader, "1")
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func meOf(t *testing.T, c *http.Client, url string) me {
	t.Helper()
	res, err := c.Get(url + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	rec := httptest.NewRecorder()
	rec.Code = res.StatusCode
	_, _ = rec.Body.ReadFrom(res.Body)
	return decode[me](t, rec)
}

func TestNothingIsReadWithoutSigningIn(t *testing.T) {
	ts, _ := shared(t)
	c := ts.Client()
	if code := call(t, c, http.MethodGet, ts.URL+"/api/runs", ""); code != http.StatusUnauthorized {
		t.Errorf("runs without sign-in: %d", code)
	}
	if m := meOf(t, c, ts.URL); !m.SignIn || m.SignedIn || m.Path == "" {
		t.Errorf("me = %+v", m)
	}
	if code := call(t, c, http.MethodGet, ts.URL+"/", ""); code != http.StatusOK {
		t.Errorf("the sign-in page: %d", code)
	}
}

func TestAViewerReadsButCannotJudgeOrRun(t *testing.T) {
	ts, signIn := shared(t)
	c := signIn("ann@example.com")
	if m := meOf(t, c, ts.URL); !m.SignedIn || m.Email != "ann@example.com" || m.CanJudge || m.CanStart {
		t.Errorf("me = %+v", m)
	}
	if code := call(t, c, http.MethodGet, ts.URL+"/api/runs", ""); code != http.StatusOK {
		t.Errorf("runs: %d", code)
	}
	if code := call(t, c, http.MethodPost, ts.URL+"/api/jobs", `{"kind":"judge","path":"`+runID+`"}`); code != http.StatusForbidden {
		t.Errorf("a viewer judged: %d", code)
	}
	if code := call(t, c, http.MethodPost, ts.URL+"/api/inputs?name=agent", "bytes"); code != http.StatusForbidden {
		t.Errorf("a viewer uploaded: %d", code)
	}
	if code := call(t, c, http.MethodPost, ts.URL+"/api/scenario-files", `{"name":"x","create":true}`); code != http.StatusForbidden {
		t.Errorf("a viewer made a scenario: %d", code)
	}
	if code := call(t, c, http.MethodGet, ts.URL+"/api/inputs", ""); code != http.StatusOK {
		t.Errorf("a viewer could not list inputs: %d", code)
	}
}

func TestAnOperatorNamedInTheConfigMayJudge(t *testing.T) {
	t.Setenv(fakeEnv, "judge")
	ts, signIn := shared(t)
	c := signIn("olga@example.com")
	if m := meOf(t, c, ts.URL); !m.CanJudge || !m.CanStart {
		t.Errorf("me = %+v", m)
	}
	if code := call(t, c, http.MethodPost, ts.URL+"/api/jobs", `{"kind":"judge","path":"`+runID+`"}`); code != http.StatusCreated {
		t.Errorf("an operator could not judge: %d", code)
	}
	if code := call(t, c, http.MethodPost, ts.URL+"/api/inputs?name=agent&filename=agent.msi", "bytes"); code != http.StatusCreated {
		t.Errorf("an operator could not upload: %d", code)
	}
}

func TestSomeoneOutsideTheOrgsDomainsIsNotSignedIn(t *testing.T) {
	ts, signIn := shared(t)
	c := signIn("eve@elsewhere.test")
	if code := call(t, c, http.MethodGet, ts.URL+"/api/runs", ""); code != http.StatusUnauthorized {
		t.Errorf("runs for an outsider: %d", code)
	}
}

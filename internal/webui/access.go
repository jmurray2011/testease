package webui

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jmurray2011/authkit"
	"github.com/jmurray2011/authkit/httpauth"
	"github.com/jmurray2011/authkit/signin"

	"github.com/jmurray2011/testease/internal/webauth"
)

// SignIn is how a shared server knows who is asking.
type SignIn struct {
	// Handler serves the sign-in routes, mounted under /auth, and checks
	// sessions and permissions.
	Handler *httpauth.Handler
	// Path is where the sign-in button sends the browser.
	Path string
	// Email names a signed-in person.
	Email func(context.Context, signin.Session) string
}

// person is who made a request and what they may do.
type person struct {
	Email string
	can   authkit.PermissionSet
}

func (p person) may(perm authkit.Permission) bool { return p.can.Has(perm) }

// local is the person at this machine on a server without sign-in: whoever
// can reach a loopback address may do anything.
var local = person{can: authkit.PermissionSet{webauth.Read: {}, webauth.Judge: {}, webauth.Start: {}}}

type personKey struct{}

func personOf(ctx context.Context) person {
	if p, ok := ctx.Value(personKey{}).(person); ok {
		return p
	}
	return person{}
}

// who works out who sent r. ok is false when nobody is signed in.
func (s *Server) who(r *http.Request) (person, bool, error) {
	if s.SignIn == nil {
		return local, true, nil
	}
	sess, ok := httpauth.SessionFrom(r.Context())
	if !ok {
		return person{}, false, nil
	}
	perms, err := s.SignIn.Handler.Permissions(r.Context(), sess)
	if err != nil {
		return person{}, true, err
	}
	return person{Email: s.SignIn.Email(r.Context(), sess), can: perms}, true, nil
}

// authorize lets an API request through when it comes from someone signed
// in who may read; each change checks its own permission. The pages and the
// sign-in routes are open, so a person can reach the sign-in button.
func (s *Server) authorize(next http.Handler) http.Handler {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/me" {
			next.ServeHTTP(w, r)
			return
		}
		p, ok, err := s.who(r)
		switch {
		case err != nil:
			fail(w, http.StatusInternalServerError, errors.New("could not work out what you may do"))
			return
		case !ok:
			fail(w, http.StatusUnauthorized, errors.New("sign in"))
			return
		case !p.may(webauth.Read):
			fail(w, http.StatusForbidden, errors.New("your account may not read records here"))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), personKey{}, p)))
	})
	if s.SignIn == nil {
		return h
	}
	return s.SignIn.Handler.Authenticate(h)
}

// me is who is signed in and what the pages should offer them.
type me struct {
	SignIn   bool   `json:"sign_in"`
	SignedIn bool   `json:"signed_in"`
	Path     string `json:"sign_in_path,omitempty"`
	Email    string `json:"email,omitempty"`
	CanJudge bool   `json:"can_judge"`
	CanStart bool   `json:"can_start"`
}

func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	out := me{SignIn: s.SignIn != nil}
	if s.SignIn != nil {
		out.Path = s.SignIn.Path
	}
	p, ok, err := s.who(r)
	if err != nil {
		fail(w, http.StatusInternalServerError, errors.New("could not work out what you may do"))
		return
	}
	if ok {
		out.SignedIn, out.Email = true, p.Email
		out.CanJudge, out.CanStart = p.may(webauth.Judge), p.may(webauth.Start)
	}
	writeJSON(w, out)
}

// permissionFor is what starting a job of kind needs.
func permissionFor(kind string) authkit.Permission {
	if kind == "judge" {
		return webauth.Judge
	}
	return webauth.Start
}

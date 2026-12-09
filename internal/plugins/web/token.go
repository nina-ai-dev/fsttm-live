package web

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// Her panel's own token (TokenFile): on a desktop with several people, her panel on this machine's loopback is the
// account's she runs in, not every account's (the user, 2026-12-09: "per-user token"). Set, every request carries
// it: as "Authorization: Bearer TOKEN", or the cookie a page got by opening the panel once with ?token=TOKEN (that
// visit is sent on to the same address without it). Unset: no token, as on a kiosk or in the app.

const tokenCookie = "nina_panel"

// readToken: the token in the file (its first line, trimmed); an empty or unreadable file is an error, never "none".
func readToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	t, _, _ := strings.Cut(string(b), "\n")
	if t = strings.TrimSpace(t); len(t) < 16 {
		return "", errors.New(path + ": no token in it (16 characters at least)")
	}
	return t, nil
}

// tokenOnly lets through only the requests that carry the token ("" none: everything through). A preflight (OPTIONS)
// carries none and is answered by cors before it.
func tokenOnly(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	same := func(s string) bool { return subtle.ConstantTimeCompare([]byte(s), []byte(token)) == 1 }
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") && same(strings.TrimPrefix(a, "Bearer ")) {
			next.ServeHTTP(rw, r)
			return
		}
		if c, err := r.Cookie(tokenCookie); err == nil && same(c.Value) {
			next.ServeHTTP(rw, r)
			return
		}
		if q := r.URL.Query(); q.Has("token") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if !same(q.Get("token")) {
				http.Error(rw, "her panel's token is not this one", http.StatusUnauthorized)
				return
			}
			http.SetCookie(rw, &http.Cookie{Name: tokenCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			var keep []string // the rest of its address as written (a flag such as ?lite stays a flag)
			for _, kv := range strings.Split(r.URL.RawQuery, "&") {
				if k, _, _ := strings.Cut(kv, "="); k != "token" && kv != "" {
					keep = append(keep, kv)
				}
			}
			to := url.URL{Path: r.URL.Path, RawQuery: strings.Join(keep, "&")}
			http.Redirect(rw, r, to.String(), http.StatusSeeOther)
			return
		}
		http.Error(rw, "her panel asks for its token (the account she runs in has it)", http.StatusUnauthorized)
	})
}

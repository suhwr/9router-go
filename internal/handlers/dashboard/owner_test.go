package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/webchanges"
)

// confirmed makes req come from the signed-in owner who just entered the
// password: what the session middleware and the confirmation dialog leave
// behind in production.
func confirmed(req *http.Request) *http.Request {
	token, err := auth.Sign(auth.Secret(), time.Now(), auth.TokenTTL)
	if err != nil {
		panic(err) // TestMain sets a secret, so this cannot depend on the test
	}
	rec := httptest.NewRecorder()
	auth.GrantStepUp(rec, req, token)
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	return req
}

// asOwner treats a request without any credential as the owner's. Tests about
// credentials bring their own, or use setupAnonymousRouter.
func asOwner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" && r.Header.Get(passwordHeader) == "" && r.Header.Get(auth.CLITokenHeader) == "" {
			confirmed(r)
			if _, err := webchanges.Allow(os.Getenv("DATA_DIR"), time.Now(), time.Minute); err != nil {
				panic(err)
			}
		}
		next.ServeHTTP(w, r)
	})
}

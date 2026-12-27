package tests

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const publicURL, clientID, clientSecret = "https://daf.example.com", "distributed-ai-framework", "a client secret"

// issuer is a small OpenID Connect provider. It checks what the controller sends as strictly as a real one.
type issuer struct {
	t   *testing.T
	url string
	key *rsa.PrivateKey

	mu     sync.Mutex
	claims m                     // of the next person
	codes  map[string]url.Values // the request of each code
	keys   int                   // 0 gives the keys, another number is the status of a failure
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	i := &issuer{t: t, key: key, codes: map[string]url.Values{}}
	mux := http.NewServeMux()
	answer := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, m{"issuer": i.url, "authorization_endpoint": i.url + "/auth", "token_endpoint": i.url + "/token", "jwks_uri": i.url + "/keys",
			"end_session_endpoint": i.url + "/logout", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.keys != 0 {
			w.WriteHeader(i.keys)
			return
		}
		answer(w, 200, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
		i.mu.Lock()
		defer i.mu.Unlock()
		q, ok := i.codes[r.PostFormValue("code")]
		delete(i.codes, r.PostFormValue("code"))
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if !ok || id != clientID || secret != clientSecret || r.PostFormValue("redirect_uri") != q.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") {
			answer(w, 400, m{"error": "invalid_grant"})
			return
		}
		c := m{"nonce": q.Get("nonce")}
		maps.Copy(c, i.claims)
		answer(w, 200, m{"access_token": "not used", "token_type": "Bearer", "expires_in": 300, "id_token": i.sign(c)})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	i.url = strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	i.person("sub-1", "aino@example.com", "auditor")
	return i
}

// person decides who signs in next.
func (i *issuer) person(subject, email string, roles ...string) m {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.claims = m{"sub": subject, "email": email, "email_verified": true, "name": "Aino A", "sid": "sid-" + subject, "resource_access": m{clientID: m{"roles": roles}, "another": m{"roles": []string{"admin"}}}}
	return i.claims
}

// sign makes a token; the claims replace the normal ones, and nil removes one.
func (i *issuer) sign(claims m) string { return i.signWith(i.key, claims) }

func (i *issuer) signWith(key *rsa.PrivateKey, claims m) string {
	all := m{"iss": i.url, "aud": clientID, "iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix()}
	maps.Copy(all, claims)
	maps.DeleteFunc(all, func(_ string, v any) bool { return v == nil })
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "k"))
	if err != nil {
		panic(err)
	}
	raw, _ := json.Marshal(all)
	signed, err := s.Sign(raw)
	if err != nil {
		panic(err)
	}
	out, _ := signed.CompactSerialize()
	return out
}

func (i *issuer) logoutToken(claims m) string {
	all := m{"jti": rand.Text(), "events": m{"http://schemas.openid.net/event/backchannel-logout": m{}}}
	maps.Copy(all, claims)
	return i.sign(all)
}

// env has the settings of a controller that uses this issuer.
func (i *issuer) env(more map[string]string) map[string]string {
	env := map[string]string{"OIDC_ISSUER": i.url, "OIDC_CLIENT_ID": clientID, "OIDC_CLIENT_SECRET": clientSecret, "DAF_PUBLIC_URL": publicURL}
	maps.Copy(env, more)
	return env
}

// browser keeps cookies and does not follow redirects by itself.
type browser struct {
	c *cluster
	i *issuer
	http.Client
	set []*http.Cookie // of the last answer
}

func (c *cluster) browser(i *issuer) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{c: c, i: i, Client: http.Client{Jar: insecureJar{jar}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// insecureJar takes the secure cookies of the public https address over the test's http.
type insecureJar struct{ http.CookieJar }

func (j insecureJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	for _, c := range cookies {
		c.Secure = false
	}
	j.CookieJar.SetCookies(u, cookies)
}

func (b *browser) send(method, path string, form url.Values) (int, http.Header, string) {
	b.c.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(b.c.t.Context(), method, b.c.url+path, body)
	if err != nil {
		b.c.t.Fatal(err)
	}
	req.Header.Set("X-Requested-With", "test")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := b.Do(req)
	if err != nil {
		b.c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		b.c.t.Fatal(err)
	}
	b.set = (&http.Response{Header: res.Header}).Cookies()
	b.c.follows(req, res, raw)
	if res.Header.Get("Cache-Control") != "no-store" {
		b.c.t.Errorf("%s %s may be cached", method, path)
	}
	return res.StatusCode, res.Header, string(raw)
}

// start goes to the issuer and gives the request there and the way back.
func (b *browser) start(query string) (asked url.Values, back string) {
	b.c.t.Helper()
	code, h, body := b.send("GET", "/auth/oidc/login"+query, nil)
	to, err := url.Parse(h.Get("Location"))
	if code != 302 || err != nil || !strings.HasPrefix(to.String(), b.i.url+"/auth?") {
		b.c.t.Fatalf("%d %s %s", code, h.Get("Location"), body)
	}
	for _, c := range b.set {
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge > 600 {
			b.c.t.Errorf("%+v", c)
		}
	}
	asked = to.Query()
	grant := rand.Text()
	b.i.mu.Lock()
	b.i.codes[grant] = asked
	b.i.mu.Unlock()
	if asked.Get("redirect_uri") != publicURL+"/auth/oidc/callback" {
		b.c.t.Fatalf("back to %s", asked.Get("redirect_uri"))
	}
	return asked, "/auth/oidc/callback?" + url.Values{"state": {asked.Get("state")}, "code": {grant}}.Encode()
}

// signOn goes the whole way and tells the status and where it led; on an error the body has the reason.
func (b *browser) signOn(query string) (int, string, string) {
	b.c.t.Helper()
	_, back := b.start(query)
	code, h, body := b.send("GET", back, nil)
	return code, h.Get("Location"), body
}

type account struct {
	ID, Email, DisplayName, Role, Language, MaxClassification string
	SingleSignOn, Disabled                                    bool
}

func (b *browser) me() (a account) {
	b.c.t.Helper()
	code, _, body := b.send("GET", "/api/v1/me", nil)
	if code != 200 {
		return account{}
	}
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		b.c.t.Fatal(err)
	}
	return a
}

func (c *cluster) account(email string) (a account) {
	c.t.Helper()
	var out struct{ Items []account }
	c.admin.get("/api/v1/users", &out)
	for _, u := range out.Items {
		if u.Email == email {
			return u
		}
	}
	return a
}

func (b *browser) signedOutElsewhere(token string) (int, string) {
	b.c.t.Helper()
	code, _, body := (&browser{c: b.c}).send("POST", "/auth/oidc/backchannel-logout", url.Values{"logout_token": {token}})
	return code, strings.TrimSpace(body)
}

func TestSingleSignOn(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(nil))
	b := c.browser(i)
	asked, back := b.start("?next=/jobs?x=1&lang=fi")
	if asked.Get("response_type") != "code" || asked.Get("scope") != "openid profile email" || asked.Get("code_challenge_method") != "S256" || asked.Get("client_id") != clientID ||
		asked.Get("ui_locales") != "fi" || len(asked.Get("state")) < 40 || len(asked.Get("nonce")) < 40 || asked.Get("state") == asked.Get("nonce") {
		t.Errorf("%v", asked)
	}
	code, h, body := b.send("GET", back, nil)
	if code != 302 || h.Get("Location") != "/jobs?x=1" {
		t.Fatalf("%d %s %s", code, h.Get("Location"), body)
	}
	strict := false
	for _, k := range b.set {
		strict = strict || (k.Name == "daf_session" && k.SameSite == http.SameSiteStrictMode && k.HttpOnly && k.Secure)
	}
	if !strict {
		t.Errorf("the session cookie: %v", b.set)
	}
	if me := b.me(); me.Role != "auditor" || me.Email != "aino@example.com" || me.DisplayName != "Aino A" || me.Language != "fi" || me.MaxClassification != "internal" {
		t.Errorf("%+v", me)
	}
	if code, _, _ := b.send("GET", "/api/v1/audit", nil); code != 200 {
		t.Errorf("an auditor from single sign-on reads the audit log: %d", code)
	}
	if code, _, _ := b.send("GET", back, nil); code != 400 {
		t.Errorf("the way back works once: %d", code)
	}
	if u := c.account("aino@example.com"); !u.SingleSignOn || c.account(adminEmail).SingleSignOn {
		t.Errorf("%+v", u)
	}
	// Nobody can sign in as this person with a password, not even with the one that stands in for a missing account.
	for _, pw := range []string{"", "no such account"} {
		(&client{c: c}).do("POST", "/api/v1/auth/login", m{"email": "aino@example.com", "password": pw}, 401, nil)
	}

	// The next time the name, the address and the role come again, and the language stays.
	i.person("sub-1", "aino.b@example.com", "Operator", "viewer", "something else")["name"] = "Aino B"
	if code, to, body := c.browser(i).signOn("?ui_locales=en"); code != 302 || to != "/" {
		t.Fatalf("%d %s %s", code, to, body)
	}
	if u := c.account("aino.b@example.com"); u.Role != "operator" || u.DisplayName != "Aino B" || u.Language != "fi" {
		t.Errorf("%+v", u)
	}
	if b.me().Role != "" {
		t.Error("a changed role ends the earlier sessions")
	}
	if n := c.count(`select count(*) from users`); n != 2 {
		t.Errorf("%d people", n)
	}
	if n := c.count(`select count(*) from sessions where id_token is not null and (encode(id_token, 'escape') like '%eyJ%' or oidc_session <> 'sid-sub-1')`); n != 0 {
		t.Error("the ID token is stored encrypted, with its session")
	}
	// A password session and a program go on as before.
	c.admin.get("/api/v1/me", nil)
	c.apiToken("ci", "viewer", "internal").get("/api/v1/me", nil)
	if log := c.logs.String(); strings.Contains(log, "eyJ") || strings.Contains(log, clientSecret) {
		t.Error("the log has a token or the secret")
	}
}

func TestTheRoleWithTheMostRightsWins(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(nil))
	for want, roles := range map[string][]string{"viewer": {"viewer"}, "auditor": {"AUDITOR", "viewer"}, "operator": {"operator", "auditor", "viewer"}, "admin": {"viewer", "Admin", "operator"}} {
		i.person("r", "r@example.com", roles...)
		b := c.browser(i)
		if code, _, body := b.signOn(""); code != 302 || b.me().Role != want {
			t.Errorf("%v: %d %s %+v", roles, code, body, b.me())
		}
	}
	// The last administrator can lose the role at the sign-in service, and the others still save their own settings.
	if _, err := c.db().Exec(t.Context(), `update users set disabled = true where email = $1`, adminEmail); err != nil {
		t.Fatal(err)
	}
	i.person("r", "r@example.com", "viewer")
	b := c.browser(i)
	if code, _, _ := b.signOn(""); code != 302 {
		t.Fatal(code)
	}
	k := &client{c: c}
	u, _ := url.Parse(c.url)
	for _, cookie := range b.Jar.Cookies(u) {
		if cookie.Name == "daf_session" {
			k.cookie = cookie
		}
	}
	k.do("PATCH", "/api/v1/me", m{"language": "fi"}, 204, nil)
}

func TestWhoIsNotLetIn(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(nil))
	c.user("viewer")
	refused := func(name string, status int, reason string) {
		t.Helper()
		b := c.browser(i)
		code, _, body := b.signOn("")
		if code != status || !strings.Contains(body, reason) {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if b.me().Role != "" {
			t.Errorf("%s: there is a session", name)
		}
	}
	i.person("n", "n@example.com", "something else")
	refused("no role", 403, "no_access")
	i.person("n", "n@example.com")["resource_access"] = nil
	refused("no roles at all", 403, "no_access")
	i.person("n", "", "viewer")
	refused("no email", 403, "no_email")
	i.person("v", "Viewer@example.com", "admin")["email_verified"] = false
	refused("somebody else's unverified address", 403, "email_taken")
	if u := c.account("viewer@example.com"); u.SingleSignOn || u.Role != "viewer" {
		t.Errorf("%+v", u)
	}
	for name, change := range map[string]m{
		"another application": {"aud": "another"}, "another issuer": {"iss": "https://other.example.com"}, "expired": {"exp": time.Now().Add(-2 * time.Minute).Unix()},
		"another nonce": {"nonce": "x"}, "no subject": {"sub": nil},
	} {
		maps.Copy(i.person("n", "n@example.com", "viewer"), change)
		refused(name, 400, "sign_in_failed")
	}
	if n := c.count(`select count(*) from users`); n != 2 {
		t.Errorf("%d people", n)
	}

	// A verified address links the account that is here, whatever the case of its letters.
	i.person("v", "Viewer@example.com", "operator")
	if code, _, body := c.browser(i).signOn(""); code != 302 {
		t.Fatal(code, body)
	}
	u := c.account("Viewer@example.com")
	if !u.SingleSignOn || u.Role != "operator" || c.count(`select count(*) from users`) != 2 {
		t.Errorf("%+v", u)
	}
	// An address of another account does not go to two people.
	i.person("v", adminEmail, "operator")
	refused("the address of another", 403, "email_taken")
	// A closed account stays closed.
	c.admin.do("PATCH", "/api/v1/users/"+u.ID, m{"disabled": true}, 204, nil)
	i.person("v", "viewer@example.com", "admin")
	refused("closed", 403, "disabled")

	// The way back belongs to the browser that began.
	i.person("n", "n@example.com", "viewer")
	_, back := c.browser(i).start("")
	if code, _, body := c.browser(i).send("GET", back, nil); code != 400 || !strings.Contains(body, "sign_in_expired") {
		t.Errorf("another browser: %d %s", code, body)
	}
	b := c.browser(i)
	asked, _ := b.start("")
	if code, _, body := b.send("GET", "/auth/oidc/callback?error=access_denied&state="+asked.Get("state"), nil); code != 400 || !strings.Contains(body, "sign_in_failed") {
		t.Errorf("refused at the service: %d %s", code, body)
	}
	for next, want := range map[string]string{"//evil.example.com": "/", "https://evil.example.com": "/", `/\evil.example.com`: "/", "jobs": "/", "": "/", "/auth/oidc/login": "/", "/nodes": "/nodes", "/%0d%0aX: y": "/%0d%0aX: y"} {
		if code, to, _ := c.browser(i).signOn("?next=" + url.QueryEscape(next)); code != 302 || to != want {
			t.Errorf("next=%s leads to %q (%d)", next, to, code)
		}
	}
}

// Somebody with an account here takes the address of a person who has not been here yet, and waits for that person's role.
func TestNobodyGetsTheAccountOfAnotherThroughAnAddress(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(nil))
	mallory := c.user("viewer")
	refused := func(email string) {
		t.Helper()
		(&client{c: c}).do("POST", "/api/v1/auth/login", m{"email": email, "password": password}, 401, nil)
	}
	enter := func(want string) *browser {
		t.Helper()
		b := c.browser(i)
		if code, _, body := b.signOn(""); code != 302 || b.me().Role != want {
			t.Fatalf("%d %s %+v", code, body, b.me())
		}
		return b
	}
	i.person("mallory", "viewer@example.com", "viewer")
	enter("viewer")
	mallory.get("/api/v1/me", nil) // an account that an administrator made keeps its password and its session when it is linked
	id := c.account("viewer@example.com").ID

	// An address that is not verified is not taken, whether it is free or not. The sign-in works, and the rest is updated.
	for _, email := range []string{"boss@example.com", adminEmail} {
		maps.Copy(i.person("mallory", email, "viewer"), m{"email_verified": false, "name": "Mallory at " + email})
		if me := enter("viewer").me(); me.ID != id || me.Email != "viewer@example.com" || me.DisplayName != "Mallory at "+email {
			t.Errorf("%+v", me)
		}
	}
	if n := c.count(`select count(*) from audit_log where actor = 'user:boss@example.com'`); n != 0 {
		t.Error("the audit log has the name of somebody else")
	}
	i.person("boss", "boss@example.com", "admin")
	if me := enter("admin").me(); me.ID == id || me.Email != "boss@example.com" {
		t.Errorf("the person has an account of their own: %+v", me)
	}
	refused("boss@example.com")
	if u := c.account("viewer@example.com"); u.ID != id || u.Role != "viewer" {
		t.Errorf("%+v", u)
	}

	// A verified address is taken.
	i.person("mallory", "mallory@example.com", "viewer")
	old := enter("viewer")
	if u := c.account("mallory@example.com"); u.ID != id {
		t.Errorf("%+v", u)
	}
	c.login("mallory@example.com", password)

	// Another subject with the verified address of an account can be another person: nothing of the earlier one stays, and
	// the role is the same here, so that it is not what ends the sessions.
	i.person("another", "mallory@example.com", "viewer")
	if me := enter("viewer").me(); me.ID != id {
		t.Errorf("%+v", me)
	}
	if old.me().Role != "" {
		t.Error("the earlier session from single sign-on goes on")
	}
	mallory.do("GET", "/api/v1/me", nil, 401, nil)
	refused("mallory@example.com")
	if n := c.count(`select count(*) from sessions s join users u on u.id = s.user_id where u.email = 'mallory@example.com'`); n != 1 {
		t.Errorf("%d sessions", n)
	}

	// Also an account that began with an address that was not verified goes to the person who has it.
	i.person("mallory", "new@example.com", "viewer")["email_verified"] = false
	squatter := enter("viewer")
	i.person("new", "new@example.com", "admin")
	enter("admin")
	if squatter.me().Role != "" {
		t.Error("the one who took the address first is still in")
	}
	i.person("mallory", "new@example.com", "viewer")["email_verified"] = false
	if code, _, body := c.browser(i).signOn(""); code != 403 || !strings.Contains(body, "email_taken") {
		t.Errorf("%d %s", code, body)
	}
}

// Checking a password takes a while, and the password can be removed meanwhile.
func TestAPasswordThatIsRemovedDuringTheSignIn(t *testing.T) {
	t.Parallel()
	c := newCluster(t, nil)
	c.user("viewer")
	tx, err := c.db().Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `update users set password_hash = '' where email = 'viewer@example.com'`); err != nil {
		t.Fatal(err)
	}
	status := make(chan int, 1)
	go func() {
		code, _, _ := (&client{c: c}).raw("POST", "/api/v1/auth/login", m{"email": "viewer@example.com", "password": password}, nil)
		status <- code
	}()
	wait(t, 10*time.Second, "the sign-in to wait for the change", func() bool {
		return c.count(`select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock' and query like 'insert into sessions%'`) == 1
	})
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code := <-status; code != 401 {
		t.Errorf("%d", code)
	}
}

func TestSigningOut(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(map[string]string{"AUTH_LOCAL_LOGIN": "true", "OIDC_PROVIDER_NAME": "Example"}))
	b := c.browser(i)
	if code, _, _ := b.signOn(""); code != 302 {
		t.Fatal(code)
	}
	code, _, body := b.send("POST", "/api/v1/auth/logout", nil)
	var out struct{ Location string }
	_ = json.Unmarshal([]byte(body), &out)
	to, err := url.Parse(out.Location)
	if code != 200 || err != nil || !strings.HasPrefix(out.Location, i.url+"/logout?") || to.Query().Get("post_logout_redirect_uri") != publicURL+"/" || to.Query().Get("client_id") != clientID || strings.Count(to.Query().Get("id_token_hint"), ".") != 2 {
		t.Errorf("%d %s", code, body)
	}
	if b.me().Role != "" {
		t.Error("the session goes on")
	}
	if _, _, body := b.send("GET", "/api/v1/auth/methods", nil); body != `{"password":true,"providerName":"Example","redirect":false,"signedOut":true,"singleSignOn":true}` {
		t.Error(body)
	}
	if code, _, _ := b.signOn(""); code != 302 {
		t.Fatal(code)
	}
	if _, _, body := b.send("GET", "/api/v1/auth/methods", nil); !strings.Contains(body, `"signedOut":false`) {
		t.Error("signing in again forgets it: " + body)
	}
	c.login(adminEmail, password).do("POST", "/api/v1/auth/logout", nil, 204, nil) // a password session ends only here
}

func TestSignOutFromTheSignInService(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(nil))
	enter := func(session string) *browser {
		t.Helper()
		i.person("sub-1", "aino@example.com", "auditor")["sid"] = session
		b := c.browser(i)
		if code, _, body := b.signOn(""); code != 302 {
			t.Fatal(code, body)
		}
		return b
	}
	first, second := enter("sid-1"), enter("sid-2")
	in := func(b *browser) bool { return b.me().Role != "" }

	// Tokens that are not valid end nothing.
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const event = "http://schemas.openid.net/event/backchannel-logout"
	good := m{"jti": "1", "sid": "sid-1", "sub": "sub-1", "events": m{event: m{}}}
	with := func(change m) m { all := maps.Clone(good); maps.Copy(all, change); return all }
	none := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + strings.Split(i.sign(good), ".")[1] + "."
	for name, token := range map[string]string{
		"nothing": "", "no token": "x", "another key": i.signWith(other, good), "without a signature": none,
		"another issuer": i.sign(with(m{"iss": "https://other.example.com"})), "another application": i.sign(with(m{"aud": "another"})), "expired": i.sign(with(m{"exp": time.Now().Add(-2 * time.Minute).Unix()})),
		"from the future": i.sign(with(m{"iat": time.Now().Add(time.Hour).Unix(), "exp": time.Now().Add(2 * time.Hour).Unix()})),
		"without events":  i.sign(with(m{"events": nil})), "another event": i.sign(with(m{"events": m{"x": m{}}})), "an event that is not an object": i.sign(with(m{"events": m{event: "x"}})),
		"with a nonce": i.sign(with(m{"nonce": "n"})), "without a session and a subject": i.sign(with(m{"sid": nil, "sub": nil})),
		"an ID token": i.sign(m{"sub": "sub-1", "sid": "sid-1", "nonce": "n"}),
	} {
		if code, body := first.signedOutElsewhere(token); code != 400 || body != `{"error":"invalid_request"}` {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := first.signedOutElsewhere(i.logoutToken(m{"sid": "unknown", "sub": "sub-1"})); code != 200 || body != "" {
		t.Errorf("an unknown session: %d %q", code, body)
	}
	if !in(first) || !in(second) {
		t.Fatal("a session has ended for nothing")
	}

	// The open page hears of it at once.
	u, _ := url.Parse(c.url + "/api/v1/events")
	req, _ := http.NewRequestWithContext(t.Context(), "GET", u.String(), nil)
	res, err := first.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	stay, _ := http.NewRequestWithContext(t.Context(), "GET", u.String(), nil)
	open, err := second.Do(stay)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Body.Close()
	began := time.Now()
	if code, body := first.signedOutElsewhere(i.logoutToken(m{"sid": "sid-1", "sub": "sub-1"})); code != 200 || body != "" {
		t.Fatalf("%d %q", code, body)
	}
	raw, err := io.ReadAll(res.Body)
	if err != nil || !strings.HasSuffix(string(raw), "data: {\"topics\":[\"session\"]}\n\n") || time.Since(began) > 5*time.Second {
		t.Errorf("%v %q after %s", err, raw, time.Since(began))
	}
	if in(first) || !in(second) {
		t.Error("only the session at the service ends, not another browser of the same person")
	}
	c.admin.submit(summarize(1))
	buf, text := make([]byte, 4096), ""
	for !strings.Contains(text, "jobs") {
		n, err := open.Body.Read(buf)
		if text += string(buf[:n]); err != nil {
			t.Fatalf("the other page goes on: %v after %q", err, text)
		}
	}
	if strings.Contains(text, "session") {
		t.Errorf("another person's page does not need to know: %q", text)
	}

	// Without a session all of the person's end, but not the one that began with a password.
	third := enter("sid-3")
	c.admin.do("PATCH", "/api/v1/users/"+c.account("aino@example.com").ID, m{"displayName": "Aino"}, 204, nil)
	if _, err := c.db().Exec(t.Context(), `insert into sessions (token_hash, user_id, expires_at) select sha256('password session'), id, now() + interval '1 hour' from users where oidc_subject = 'sub-1'`); err != nil {
		t.Fatal(err)
	}
	if code, _ := first.signedOutElsewhere(i.logoutToken(m{"sub": "sub-1"})); code != 200 {
		t.Fatal(code)
	}
	if in(second) || in(third) {
		t.Error("all of them end")
	}
	if n := c.count(`select count(*) from sessions s join users u on u.id = s.user_id where u.oidc_subject = 'sub-1'`); n != 1 {
		t.Errorf("%d sessions", n)
	}
	c.admin.get("/api/v1/me", nil)
	if strings.Contains(c.logs.String(), "eyJ") {
		t.Error("the log has a token")
	}
}

func TestTheKeysOfTheSignInServiceCannotBeFetched(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(nil))
	i.mu.Lock()
	i.keys = 503
	i.mu.Unlock()
	b := c.browser(i)
	if code, body := b.signedOutElsewhere(i.logoutToken(m{"sid": "x"})); code != 503 || body != `{"error":"unavailable"}` {
		t.Errorf("%d %s", code, body)
	}
	if code, _, body := b.signOn(""); code != 503 || !strings.Contains(body, "sign_in_unavailable") {
		t.Errorf("%d %s", code, body)
	}
	i.mu.Lock()
	i.keys = 0
	i.mu.Unlock()
	if code, _, body := b.signOn(""); code != 302 {
		t.Errorf("it works again: %d %s", code, body)
	}
}

func TestOnlySingleSignOn(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	// The first start has a password, to have an administrator for the test.
	c := newCluster(t, i.env(nil))
	c.stop()
	c.env["AUTH_LOCAL_LOGIN"] = "false"
	c.start()
	(&client{c: c}).do("POST", "/api/v1/auth/login", m{"email": adminEmail, "password": password}, 403, nil)
	c.admin.do("POST", "/api/v1/users", m{"email": "x@example.com", "displayName": "x", "role": "viewer", "password": password}, 409, nil)
	var users struct{ Items []account }
	c.admin.get("/api/v1/users", &users)
	c.admin.do("PATCH", "/api/v1/users/"+users.Items[0].ID, m{"password": password}, 409, nil)

	b := c.browser(i)
	redirect := func(want bool) {
		t.Helper()
		_, _, body := b.send("GET", "/api/v1/auth/methods", nil)
		var out struct{ Redirect, Password bool }
		if err := json.Unmarshal([]byte(body), &out); err != nil || out.Redirect != want || out.Password {
			t.Errorf("%s, want %v", body, want)
		}
	}
	redirect(true)
	b.start("") // the person's own click
	redirect(true)
	b.start("?auto=1") // the page did it, and is here again: something is wrong
	redirect(false)
	if code, _, _ := b.signOn("?auto=1"); code != 302 {
		t.Fatal(code)
	}
	redirect(true)
	if code, _, _ := b.send("POST", "/api/v1/auth/logout", nil); code != 200 {
		t.Fatal(code)
	}
	redirect(false) // has just signed out

	// Without a provider nobody could sign in, so the setting has no effect alone.
	c.stop()
	for _, k := range []string{"OIDC_ISSUER", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET"} {
		delete(c.env, k)
	}
	c.start()
	c.login(adminEmail, password)
	alone := c.browser(i)
	if _, _, body := alone.send("GET", "/api/v1/auth/methods", nil); body != `{"password":true,"providerName":"","redirect":false,"signedOut":false,"singleSignOn":false}` {
		t.Error(body)
	}
	for _, path := range []string{"/auth/oidc/login", "/auth/oidc/callback?state=12345678&code=x"} {
		if code, _, _ := alone.send("GET", path, nil); code != 404 {
			t.Errorf("%s: %d", path, code)
		}
	}
	if code, _ := alone.signedOutElsewhere(i.logoutToken(m{"sid": "x"})); code != 404 {
		t.Error(code)
	}
}

func TestTheSignInServiceIsDown(t *testing.T) {
	t.Parallel()
	i := newIssuer(t)
	c := newCluster(t, i.env(map[string]string{"OIDC_ISSUER": "http://localhost:1"})) // the controller starts without it
	if code, _, body := c.browser(i).send("GET", "/auth/oidc/login", nil); code != 503 || !strings.Contains(body, "sign_in_unavailable") {
		t.Errorf("%d %s", code, body)
	}
	if code, body := c.browser(i).signedOutElsewhere(i.logoutToken(m{"sid": "x"})); code != 503 || !strings.Contains(body, "unavailable") {
		t.Errorf("%d %s", code, body)
	}
}

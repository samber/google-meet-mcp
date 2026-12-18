// Package googletest is a fake of the Google endpoints the server calls
// during a sign-in and a Meet space read: the authorization page, the
// token endpoint with signed ID tokens, and the Meet API spaces.get route.
// It exists for tests only.
package googletest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v3"
	"golang.org/x/oauth2"

	"github.com/samber/google-meet-mcp/internal/google"
)

const (
	// ClientID is the Google OAuth client id the fake accepts.
	ClientID = "google-client-id"
	// ClientSecret is the Google OAuth client secret the fake accepts.
	ClientSecret = "google-client-secret"

	// AccessToken is the Google access token every exchange returns.
	AccessToken = "google-access-token"
	// RefreshToken is the Google refresh token every exchange returns.
	RefreshToken = "google-refresh-token"

	// DefaultSub is the Google account id every sign-in yields unless a test
	// changes it.
	DefaultSub = "google-sub-1"
	// DefaultEmail is the e-mail address of that account.
	DefaultEmail = "Ada@Example.com"

	// Paths the fake serves, relative to its base URL.
	pathAuth   = "/auth"
	pathToken  = "/token"
	pathRevoke = "/revoke"
	pathMeet   = "/meet/"
	pathSpaces = "/meet/v2/spaces/"
	// pathConferences lists conference records; pathDrive is the Drive v3 root.
	pathConferences = "/meet/v2/conferenceRecords"
	pathDrive       = "/drive/v3/"
	// pathSmartNotes lists the smart notes of one conference record.
	pathSmartNotes = pathConferences + "/{id}/smartNotes"
	// pathExport is the Drive export route of one document.
	pathExport = pathDrive + "files/{id}/export"

	// keyID names the fake's signing key in ID token headers.
	keyID = "googletest-1"
	// rsaKeyBits matches the size of Google's own ID token keys.
	rsaKeyBits = 2048
	// idTokenLifetime is the lifetime Google gives an ID token.
	idTokenLifetime = time.Hour
	// accessTokenLifetime is the expires_in of every token response.
	accessTokenLifetime = time.Hour
)

// signingKey is shared by every fake of the test binary: generating an RSA
// key per server would cost seconds over a suite that builds hundreds.
var signingKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, rsaKeyBits) })

// Behavior is what the fake answers; tests change it with Configure.
type Behavior struct {
	// Sub, Email, EmailVerified and HD are the ID token's identity claims; an
	// empty HD is a consumer account.
	Sub, Email    string
	EmailVerified bool
	HD            string
	// Scope is the token response's granted scope.
	Scope string
	// NoRefreshToken leaves the refresh token out of the token response.
	NoRefreshToken bool
	// Nonce, when set, replaces the nonce the authorization request sent in
	// the ID token.
	Nonce string
	// NoIDToken leaves the ID token out of the token response.
	NoIDToken bool
	// Issuer and Audience, when set, replace the ID token's iss (the fake's
	// base URL) and aud (ClientID).
	Issuer, Audience string
}

// grant is what an authorization code stands for.
type grant struct {
	challenge, nonce string
}

// Server is the fake Google. Serve its Handler at Base.
type Server struct {
	t    *testing.T
	base string
	key  *rsa.PrivateKey

	mu       sync.Mutex
	behavior Behavior
	codes    map[string]grant
	// redirectURI is the one redirect URI the authorization page accepts;
	// empty until UpstreamConfig registers it.
	redirectURI string
	// meetAuth holds the Authorization header of each Meet API request.
	meetAuth []string
}

// New returns a fake whose handler will be served at base (an absolute URL
// with no trailing slash).
func New(t *testing.T, base string) *Server {
	t.Helper()

	key, err := signingKey()
	if err != nil {
		t.Fatalf("googletest: generate signing key: %v", err)
	}

	return &Server{
		t: t, base: base, key: key,
		behavior: Behavior{
			Sub: DefaultSub, Email: DefaultEmail, EmailVerified: true,
			Scope: strings.Join(google.Scopes, " "),
		},
		codes: map[string]grant{},
	}
}

// Configure changes what the fake answers from now on.
func (s *Server) Configure(fn func(b *Behavior)) {
	s.mu.Lock()
	defer s.mu.Unlock()

	fn(&s.behavior)
}

// MeetAuthorizations returns the Authorization header of every Meet API
// request so far.
func (s *Server) MeetAuthorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.meetAuth)
}

// UpstreamConfig is the google.UpstreamConfig that reaches the fake, with
// redirectURL as the OAuth callback. It registers redirectURL as the only
// redirect URI the fake's authorization page accepts, as a Google OAuth
// client's settings do.
func (s *Server) UpstreamConfig(redirectURL string) google.UpstreamConfig {
	s.mu.Lock()
	s.redirectURI = redirectURL
	s.mu.Unlock()

	return google.UpstreamConfig{
		ClientID:     ClientID,
		ClientSecret: ClientSecret,
		RedirectURL:  redirectURL,
		Endpoint: oauth2.Endpoint{
			AuthURL:   s.base + pathAuth,
			TokenURL:  s.base + pathToken,
			AuthStyle: oauth2.AuthStyleInParams,
		},
		MeetBaseURL:  s.base + pathMeet,
		DriveBaseURL: s.base + pathDrive,
		RevokeURL:    s.base + pathRevoke,
	}
}

// Verifier checks the fake's ID tokens as the server checks Google's.
func (s *Server) Verifier() *oidc.IDTokenVerifier {
	keys := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&s.key.PublicKey}}

	return oidc.NewVerifier(s.base, keys, &oidc.Config{ClientID: ClientID})
}

// Handler serves the fake's endpoints.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+pathAuth, s.serveAuth)
	mux.HandleFunc("POST "+pathToken, s.serveToken)
	mux.HandleFunc("POST "+pathRevoke, func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET "+pathSpaces+"{id}", s.serveSpace)
	mux.HandleFunc("GET "+pathConferences, s.serveConferences)
	mux.HandleFunc("GET "+pathSmartNotes, s.serveSmartNotes)
	mux.HandleFunc("GET "+pathExport, s.serveExport)

	return mux
}

// serveAuth signs the browser in at once: it sends it back to the registered
// redirect URI with a code bound to the request's PKCE challenge and nonce.
func (s *Server) serveAuth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != ClientID || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	registered := s.redirectURI
	s.mu.Unlock()

	// Like Google, the fake accepts only the exact registered redirect URI.
	if registered == "" || q.Get("redirect_uri") != registered {
		http.Error(w, "redirect_uri not registered", http.StatusBadRequest)
		return
	}

	code := rand.Text()

	s.mu.Lock()
	s.codes[code] = grant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}
	s.mu.Unlock()

	// The target is the registered URI: the request only adds the query.
	http.Redirect(w, r, registered+"?"+url.Values{"state": {q.Get("state")}, "code": {code}}.Encode(), http.StatusFound)
}

// serveToken exchanges a code from serveAuth whose PKCE verifier matches.
func (s *Server) serveToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	g, ok := s.codes[r.PostForm.Get("code")]
	delete(s.codes, r.PostForm.Get("code"))
	b := s.behavior
	s.mu.Unlock()

	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || r.PostForm.Get("client_id") != ClientID || r.PostForm.Get("client_secret") != ClientSecret ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}

	nonce := g.nonce
	if b.Nonce != "" {
		nonce = b.Nonce
	}

	resp := map[string]any{
		"access_token": AccessToken,
		"token_type":   "Bearer",
		"expires_in":   int(accessTokenLifetime.Seconds()),
		"scope":        b.Scope,
	}
	if !b.NoIDToken {
		resp["id_token"] = s.idToken(b, nonce)
	}

	if !b.NoRefreshToken {
		resp["refresh_token"] = RefreshToken
	}

	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) idToken(b Behavior, nonce string) string {
	iss, aud := s.base, ClientID
	if b.Issuer != "" {
		iss = b.Issuer
	}

	if b.Audience != "" {
		aud = b.Audience
	}

	now := time.Now()
	claims := map[string]any{
		"iss": iss, "aud": aud, "sub": b.Sub,
		"email": b.Email, "email_verified": b.EmailVerified,
		"iat": now.Unix(), "exp": now.Add(idTokenLifetime).Unix(),
	}

	if nonce != "" {
		claims["nonce"] = nonce
	}

	if b.HD != "" {
		claims["hd"] = b.HD
	}

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: s.key, KeyID: keyID}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		s.t.Errorf("googletest: signer: %v", err)
		return ""
	}

	payload, err := json.Marshal(claims)
	if err != nil {
		s.t.Errorf("googletest: claims: %v", err)
		return ""
	}

	jws, err := signer.Sign(payload)
	if err != nil {
		s.t.Errorf("googletest: sign: %v", err)
		return ""
	}

	out, err := jws.CompactSerialize()
	if err != nil {
		s.t.Errorf("googletest: serialize: %v", err)
	}

	return out
}

// serveSpace answers a spaces.get call with one space named as asked and
// records who asked.
func (s *Server) serveSpace(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.meetAuth = append(s.meetAuth, r.Header.Get("Authorization"))
	s.mu.Unlock()

	s.writeJSON(w, http.StatusOK, map[string]any{
		"name": "spaces/" + strings.TrimPrefix(r.URL.Path, pathSpaces), "meetingCode": "abc-mnop-xyz",
		"meetingUri": "https://meet.google.com/abc-mnop-xyz",
		"config":     map[string]any{"accessType": "TRUSTED", "entryPointAccess": "ALL"},
	})
}

// serveConferences answers conferenceRecords.list with one ended conference.
func (s *Server) serveConferences(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.meetAuth = append(s.meetAuth, r.Header.Get("Authorization"))
	s.mu.Unlock()

	s.writeJSON(w, http.StatusOK, map[string]any{"conferenceRecords": []map[string]any{{
		"name": "conferenceRecords/c1", "space": "spaces/s1",
		"startTime": "2026-12-01T10:00:00Z", "endTime": "2026-12-01T10:30:00Z",
	}}})
}

// serveSmartNotes answers smartNotes.list with one generated note whose Doc id
// is the one serveExport exports.
func (s *Server) serveSmartNotes(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.meetAuth = append(s.meetAuth, r.Header.Get("Authorization"))
	s.mu.Unlock()

	s.writeJSON(w, http.StatusOK, map[string]any{"smartNotes": []map[string]any{{
		"name":            "conferenceRecords/" + r.PathValue("id") + "/smartNotes/n1",
		"state":           "FILE_GENERATED",
		"docsDestination": map[string]any{"document": "fake-notes-doc", "exportUri": "https://docs.google.com/document/d/fake-notes-doc"},
	}}})
}

// serveExport answers a Drive files.export call with a short plain text.
func (s *Server) serveExport(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.meetAuth = append(s.meetAuth, r.Header.Get("Authorization"))
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("Notes of the fake meeting."))
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.t.Errorf("googletest: write answer: %v", err)
	}
}

package access

import (
	"crypto/subtle"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/krun-dev/krun/internal/config"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"golang.org/x/oauth2"
)

const (
	SessionType   = "krun-access-session+jwt"
	AssertionType = "krun-access-assertion+jwt"
)

var opaque = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

func ValidRedirect(path string) bool {
	if len(path) > 8192 || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "#\\\r\n") {
		return false
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.Host != "" || u.IsAbs() || !strings.HasPrefix(u.Path, "/") ||
		strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\\r\n\x00") || strings.HasPrefix(u.Path, "/cdn-cgi/access/") {
		return false
	}
	for _, p := range strings.Split(u.Path, "/") {
		if p == "." || p == ".." {
			return false
		}
	}
	return true
}

// The only allowed cross-origin CLI redirect is the listener opened by the
// native client. Approval is explicit; possession of the code alone is useless.
func ValidateStart(h domain.AccessHandoff) error {
	c := h.Login
	invalid := domain.Problem(400, "ACCESS_REQUEST_INVALID", "Invalid login request")
	if c == nil || !ValidRedirect(h.RedirectPath) {
		return invalid
	}
	if c.CLICallback == "" && c.CLIState == "" && c.Challenge == "" {
		if !opaque.MatchString(c.State) {
			return invalid
		}
		return nil
	}
	dest, err := url.Parse(c.CLICallback)
	if err != nil || !opaque.MatchString(c.CLIState) || len(c.Challenge) != 43 || !opaque.MatchString(c.Challenge) {
		return invalid
	}
	port, err := strconv.Atoi(dest.Port())
	if err != nil || port < 1024 || port > 65535 || c.CLICallback != "http://127.0.0.1:"+strconv.Itoa(port)+"/callback" {
		return invalid
	}
	return nil
}

// Separate namespaces prevent a client-provided OAuth state from being used
// in place of a PKCE proof or a browser-bound exchange.
func Binding(c domain.AccessLoginContext) string {
	if c.CLICallback != "" {
		return securetoken.Digest("cli:" + c.Challenge)
	}
	return securetoken.Digest("web:" + c.State)
}

func ExchangeBinding(state, verifier string) (string, error) {
	if opaque.MatchString(verifier) && state == "" {
		return securetoken.Digest("cli:" + oauth2.S256ChallengeFromVerifier(verifier)), nil
	}
	if opaque.MatchString(state) && verifier == "" {
		return securetoken.Digest("web:" + state), nil
	}
	return "", invalidCredential()
}

func CheckTarget(target domain.AccessTarget, p domain.AccessPolicy, generation int64, pool string) error {
	if p.Mode == "public" || p.Aud == "" || p.Aud != target.Aud || p.WorkerID != target.WorkerID ||
		p.Environment != target.Environment || p.RuntimePool != pool || target.Host == "" {
		return domain.Forbidden()
	}
	if generation != target.RouteGeneration || p.PolicyVersion != target.PolicyVersion {
		return domain.Unavailable("ACCESS_ROUTE_STALE", "Refresh the access policy and route")
	}
	return nil
}

func Eligible(c config.AccessConfig, p domain.AccessPolicy, s domain.AccessSession) bool {
	for _, source := range c.Providers {
		if source.ID == s.ProviderID {
			return s.AuthenticatedAtMS >= p.ReauthAfterMS && Allowed(p, s.ProviderID, s.Subject, s.Sub, s.UserID,
				s.Email, s.EmailVerified, s.Groups, source.GroupMatch)
		}
	}
	return false
}

func NewSession(c config.AccessConfig, provider string, id domain.ExternalIdentity, now time.Time) domain.AccessSession {
	ttl, _ := time.ParseDuration(c.CenterSessionTTL)
	return domain.AccessSession{
		ID: securetoken.NewID("asid"), ProviderID: provider, Subject: id.Subject,
		Sub:    "usr_" + securetoken.Digest(provider+"\x00"+id.Subject),
		UserID: id.ExternalID, Name: id.Name, Email: id.Email, EmailVerified: id.EmailVerified,
		Groups: id.Visitor.Groups, AuthenticatedAtMS: now.UnixMilli(), ExpiresAt: now.Add(ttl),
	}
}

type Claims struct {
	Issuer     string   `json:"iss"`
	Audience   []string `json:"aud"`
	Subject    string   `json:"sub"`
	Provider   string   `json:"identity_provider,omitempty"`
	Email      string   `json:"email,omitempty"`
	UserID     string   `json:"user_id,omitempty"`
	Type       string   `json:"type,omitempty"`
	CommonName string   `json:"common_name,omitempty"`
	Issued     int64    `json:"iat"`
	Expiry     int64    `json:"exp"`
	Host       string   `json:"krun_host,omitempty"`
	Version    int64    `json:"krun_pv,omitempty"`
	IssuedMS   int64    `json:"iat_ms,omitempty"`
	Session    string   `json:"sid,omitempty"`
}

func invalidCredential() error {
	return domain.Problem(401, "ACCESS_CREDENTIAL_INVALID", "Invalid or expired access credential")
}

func sign(c config.AccessConfig, typ string, claims Claims) (string, error) {
	key, kid := c.SigningMaterial()
	if key == nil {
		return "", domain.Unavailable("ACCESS_KEY_UNAVAILABLE", "Missing Access signing key")
	}
	opts := new(jose.SignerOptions).WithType(jose.ContentType(typ)).WithHeader("kid", kid)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, opts)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signature, err := signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return signature.CompactSerialize()
}

func sessionClaims(p domain.AccessPolicy, s domain.AccessSession) Claims {
	claims := Claims{Subject: s.Sub, Provider: s.ProviderID, Audience: []string{p.Aud}}
	if p.IdentityDelivery != "none" {
		if slices.Contains(p.IdentityFields, "email") && s.EmailVerified {
			claims.Email = s.Email
		}
		if slices.Contains(p.IdentityFields, "user_id") {
			claims.UserID = s.UserID
		}
	}
	return claims
}

func IssueSession(c config.AccessConfig, p domain.AccessPolicy, s domain.AccessSession, host string, now time.Time) (string, int64, error) {
	ttl, err := time.ParseDuration(p.SessionDuration)
	if err != nil || now.UnixMilli() <= p.RevokedBeforeMS || !Eligible(c, p, s) {
		return "", 0, domain.Forbidden()
	}
	claims := sessionClaims(p, s)
	claims.Host = host
	claims.Session = s.ID
	claims.Issuer = c.PublicURL
	claims.Version = p.PolicyVersion
	claims.Issued = now.Unix()
	claims.IssuedMS = now.UnixMilli()
	claims.Expiry = min(now.Add(ttl).Unix(), s.ExpiresAt.Unix())
	if claims.Expiry <= claims.Issued {
		return "", 0, invalidCredential()
	}
	token, err := sign(c, SessionType, claims)
	// Reserve room for cookie name and attributes, including Max-Age.
	if len(token)+128 >= 4096 {
		return "", 0, domain.Invalid("ACCESS_COOKIE_TOO_LARGE", "Access cookie is too large")
	}
	return token, claims.Expiry, err
}

func VerifySession(c config.AccessConfig, p domain.AccessPolicy, host, token string, now time.Time) (Claims, error) {
	if len(token) > 4096 {
		return Claims{}, invalidCredential()
	}
	obj, err := jose.ParseSignedCompact(token, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil || len(obj.Signatures) != 1 {
		return Claims{}, invalidCredential()
	}
	header := obj.Signatures[0].Protected
	key := c.VerificationKey(header.KeyID)
	if key == nil || header.ExtraHeaders["typ"] != SessionType {
		return Claims{}, invalidCredential()
	}
	payload, err := obj.Verify(key)
	var claims Claims
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.Subject == "" || claims.Session == "" ||
		claims.Issuer != c.PublicURL || claims.Host != host || claims.Version != p.PolicyVersion ||
		len(claims.Audience) != 1 || claims.Audience[0] != p.Aud || claims.IssuedMS <= p.RevokedBeforeMS || now.Unix() >= claims.Expiry {
		return Claims{}, invalidCredential()
	}
	return claims, nil
}

func Identity(p domain.AccessPolicy, s domain.AccessSession) map[string]any {
	info := map[string]any{"sub": s.Sub}
	claims := sessionClaims(p, s)
	if claims.Email != "" {
		info["email"] = claims.Email
	}
	if claims.UserID != "" {
		info["user_id"] = claims.UserID
	}
	if slices.Contains(p.IdentityFields, "groups") {
		info["groups"] = s.Groups
	}
	return info
}

func ServiceClaims(p domain.AccessPolicy, id, secret string, now time.Time) (Claims, error) {
	for _, t := range p.ServiceTokens {
		if t.ClientID == id && t.RevokedAt == nil && t.ExpiresAt.After(now) && secret != "" &&
			subtle.ConstantTimeCompare([]byte(t.SecretHash), []byte(securetoken.Digest(secret))) == 1 {
			// Match Cloudflare Access service token assertions: type is "app",
			// sub is empty (not a human user), and common_name carries the client ID.
			return Claims{Audience: []string{p.Aud}, Subject: "", Type: "app", CommonName: id, Expiry: t.ExpiresAt.Unix()}, nil
		}
	}
	return Claims{}, invalidCredential()
}

func IssueAssertion(c config.AccessConfig, claims Claims, now time.Time) (string, int64, error) {
	ttl, _ := time.ParseDuration(c.AssertionTTL)
	claims.Expiry = min(claims.Expiry, now.Add(ttl).Unix())
	if claims.Expiry <= now.Unix() {
		return "", 0, invalidCredential()
	}
	claims.Issued = now.Unix()
	claims.Issuer = c.PublicURL
	if claims.Type == "" {
		claims.Type = "app"
	}
	claims.Session = ""
	claims.IssuedMS = 0
	claims.Version = 0
	claims.Host = ""
	assertion, err := sign(c, AssertionType, claims)
	return assertion, claims.Expiry, err
}

package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	CapRead  = "ax/read"
	CapWrite = "ax/write"
	CapAdmin = "ax/admin"
)

var (
	ErrInvalidToken     = errors.New("auth: invalid token format")
	ErrTokenExpired     = errors.New("auth: token expired")
	ErrInvalidSignature = errors.New("auth: invalid token signature")
	ErrUnauthorized     = errors.New("auth: unauthorized for resource or action")
	ErrEscalationDenied = errors.New("auth: attenuation cannot exceed parent capabilities or expiry")
)

type Capability struct {
	With string `json:"with"` // e.g. "ax://andy@abloz.com/docs/*" or "ax://andy@abloz.com/docs/a.txt"
	Can  string `json:"can"`  // "ax/read", "ax/write", "ax/admin"
}

type Claims struct {
	Iss string       `json:"iss"` // "ed25519:<base64>"
	Aud string       `json:"aud"` // "ed25519:<base64>" or agent ID
	Exp int64        `json:"exp"`
	Att []Capability `json:"att"`
	Prf []string     `json:"prf,omitempty"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

// IssuerID formats an Ed25519 public key as a UCAN/DID-like identifier.
func IssuerID(pub ed25519.PublicKey) string {
	return "ed25519:" + base64.StdEncoding.EncodeToString(pub)
}

// IssueRoot issues a root UCAN/JWT signed by priv.
func IssueRoot(priv ed25519.PrivateKey, aud string, ttl time.Duration, att []Capability) (string, error) {
	if len(priv) != ed25519.PrivateKeySize || aud == "" || ttl <= 0 || !validCaps(att) {
		return "", ErrInvalidToken
	}
	pub := priv.Public().(ed25519.PublicKey)
	claims := Claims{
		Iss: IssuerID(pub),
		Aud: aud,
		Exp: time.Now().Add(ttl).Unix(),
		Att: att,
	}
	return signClaims(priv, claims)
}

// Attenuate delegates a monotonically attenuated child token from parentToken.
func Attenuate(parentToken string, holderPriv ed25519.PrivateKey, newAud string, ttl time.Duration, att []Capability) (string, error) {
	if len(holderPriv) != ed25519.PrivateKeySize || newAud == "" || ttl <= 0 || !validCaps(att) {
		return "", ErrInvalidToken
	}
	parentClaims, err := Verify(parentToken, time.Now())
	if err != nil {
		return "", err
	}
	holderID := IssuerID(holderPriv.Public().(ed25519.PublicKey))
	if parentClaims.Aud != "" && parentClaims.Aud != holderID {
		return "", fmt.Errorf("%w: holder %s is not parent aud %s", ErrUnauthorized, holderID, parentClaims.Aud)
	}

	exp := time.Now().Add(ttl).Unix()
	if exp > parentClaims.Exp {
		exp = parentClaims.Exp
	}

	for _, c := range att {
		if !capabilitiesCover(parentClaims.Att, c) {
			return "", fmt.Errorf("%w: %s on %s", ErrEscalationDenied, c.Can, c.With)
		}
	}

	claims := Claims{
		Iss: holderID,
		Aud: newAud,
		Exp: exp,
		Att: att,
		Prf: []string{parentToken},
	}
	return signClaims(holderPriv, claims)
}

// Verify validates the token signature, expiration, and any parent proof chain offline.
func Verify(token string, now time.Time) (*Claims, error) {
	return verify(token, now, "", 0)
}

// VerifyFor anchors every proof to a trusted root and binds the final audience.
func VerifyFor(token string, now time.Time, root, audience string) (*Claims, error) {
	if root == "" || audience == "" {
		return nil, ErrUnauthorized
	}
	claims, err := verify(token, now, root, 0)
	if err != nil {
		return nil, err
	}
	if claims.Aud != audience {
		return nil, ErrUnauthorized
	}
	return claims, nil
}
func validCaps(caps []Capability) bool {
	if len(caps) == 0 {
		return false
	}
	for _, c := range caps {
		if capRank(c.Can) == 0 || !strings.HasPrefix(c.With, "ax://") || strings.Contains(strings.TrimSuffix(c.With, "/*"), "*") {
			return false
		}
	}
	return true
}
func verify(token string, now time.Time, root string, depth int) (*Claims, error) {
	if depth > 12 || len(token) > 65536 {
		return nil, ErrInvalidToken
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidToken
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	var hdr jwtHeader
	if err != nil || json.Unmarshal(headerBytes, &hdr) != nil || hdr.Alg != "EdDSA" || hdr.Typ != "JWT" {
		return nil, ErrInvalidToken
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: payload decode: %v", ErrInvalidToken, err)
	}
	var claims Claims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, fmt.Errorf("%w: claims json: %v", ErrInvalidToken, err)
	}

	if claims.Aud == "" || !validCaps(claims.Att) {
		return nil, ErrInvalidToken
	}
	if len(claims.Prf) == 0 && root != "" && claims.Iss != root {
		return nil, ErrUnauthorized
	}
	if now.Unix() >= claims.Exp {
		return nil, ErrTokenExpired
	}

	pub, err := parseIssuerPubKey(claims.Iss)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: sig decode: %v", ErrInvalidToken, err)
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if !ed25519.Verify(pub, signingInput, sig) {
		return nil, ErrInvalidSignature
	}

	// Verify proof chain if present
	if len(claims.Prf) > 0 {
		var parentCaps []Capability
		var minParentExp int64
		for _, pTok := range claims.Prf {
			pClaims, err := verify(pTok, now, root, depth+1)
			if err != nil {
				return nil, fmt.Errorf("parent proof invalid: %w", err)
			}
			if pClaims.Aud != "" && pClaims.Aud != claims.Iss {
				return nil, fmt.Errorf("%w: proof aud %s != iss %s", ErrUnauthorized, pClaims.Aud, claims.Iss)
			}
			parentCaps = append(parentCaps, pClaims.Att...)
			if minParentExp == 0 || pClaims.Exp < minParentExp {
				minParentExp = pClaims.Exp
			}
		}
		if claims.Exp > minParentExp {
			return nil, ErrEscalationDenied
		}
		for _, c := range claims.Att {
			if !capabilitiesCover(parentCaps, c) {
				return nil, fmt.Errorf("%w: %s on %s", ErrEscalationDenied, c.Can, c.With)
			}
		}
	}

	return &claims, nil
}

// Authorize checks if claims permit action ("ax/read", "ax/write", "ax/admin") on targetURI.
func Authorize(claims *Claims, targetURI string, action string) error {
	if claims == nil || capRank(action) == 0 {
		return ErrUnauthorized
	}
	if capabilitiesCover(claims.Att, Capability{With: targetURI, Can: action}) {
		return nil
	}
	return fmt.Errorf("%w: %s on %s", ErrUnauthorized, action, targetURI)
}

func signClaims(priv ed25519.PrivateKey, claims Claims) (string, error) {
	hdr := jwtHeader{Alg: "EdDSA", Typ: "JWT"}
	hb, err := json.Marshal(hdr)
	if err != nil {
		return "", err
	}
	cb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(cb)
	sig := ed25519.Sign(priv, []byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func parseIssuerPubKey(iss string) (ed25519.PublicKey, error) {
	if !strings.HasPrefix(iss, "ed25519:") {
		return nil, fmt.Errorf("%w: unsupported issuer %q", ErrInvalidToken, iss)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(iss, "ed25519:"))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: invalid ed25519 issuer key", ErrInvalidToken)
	}
	return ed25519.PublicKey(b), nil
}

func capabilitiesCover(granted []Capability, req Capability) bool {
	for _, g := range granted {
		if capRank(g.Can) >= capRank(req.Can) && resourceCovers(g.With, req.With) {
			return true
		}
	}
	return false
}

func capRank(c string) int {
	switch c {
	case CapAdmin:
		return 3
	case CapWrite:
		return 2
	case CapRead:
		return 1
	default:
		return 0
	}
}

func resourceCovers(pattern, target string) bool {
	if pattern == target {
		return true
	}
	if strings.HasSuffix(pattern, "/*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(target, prefix) || target+"/" == prefix
	}
	return false
}

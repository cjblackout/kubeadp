// Copyright Contributors to the kubeadp project

package a2a

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	// DefaultSigningSecretName is the Secret storing the operator's Ed25519 signing keyset.
	DefaultSigningSecretName = "kubeadp-a2a-signing-keys"
	// DefaultSigningSecretKey is the data key inside the signing Secret.
	DefaultSigningSecretKey = "keys.json"
	// DefaultMeshAudience is the default and primary A2A mesh audience.
	DefaultMeshAudience = "kubeadp-mesh"
	// DefaultServerAudience is the audience the operator REST API (the server)
	// accepts. It is projected in the same SA token volume as the mesh audience
	// so one token works for both the mesh and the operator control plane.
	DefaultServerAudience = "kubeadp-server"
	// DefaultIssuer is the JWT issuer claim for operator-minted A2A credentials.
	DefaultIssuer = "kubeadp-operator"

	// DefaultRotationInterval is how long an active key is used before rotation.
	DefaultRotationInterval = 24 * time.Hour
	// DefaultOverlapWindow is how long a retired key remains in the JWKS for verification.
	DefaultOverlapWindow = 2 * time.Hour

	// DefaultCredentialTTL is the default lifetime of a minted A2A credential.
	DefaultCredentialTTL = 5 * time.Minute
	// MinCredentialTTL is the minimum allowed lifetime.
	MinCredentialTTL = 30 * time.Second
	// MaxCredentialTTL is the maximum allowed lifetime.
	MaxCredentialTTL = 15 * time.Minute
)

// AllowedAudiences defines the fixed server-side allow-list of audiences.
var AllowedAudiences = map[string]struct{}{
	DefaultMeshAudience: {},
}

// IsAllowedAudience returns true if aud is in the fixed server-side allow-list.
func IsAllowedAudience(aud string) bool {
	_, ok := AllowedAudiences[aud]
	return ok
}

// SigningKey represents an Ed25519 key pair in the operator's keyset.
type SigningKey struct {
	KID        string     `json:"kid"`
	PrivateKey []byte     `json:"privateKey"`
	PublicKey  []byte     `json:"publicKey"`
	CreatedAt  time.Time  `json:"createdAt"`
	NotAfter   time.Time  `json:"notAfter"`
	RetiredAt  *time.Time `json:"retiredAt,omitempty"`
}

// Keyset holds the active and overlapping Ed25519 signing keys.
type Keyset struct {
	ActiveKID string       `json:"activeKid"`
	Keys      []SigningKey `json:"keys"`
}

// ParseKeyset unmarshals a JSON-encoded Keyset.
func ParseKeyset(data []byte) (*Keyset, error) {
	if len(data) == 0 {
		return &Keyset{}, nil
	}
	var ks Keyset
	if err := json.Unmarshal(data, &ks); err != nil {
		return nil, fmt.Errorf("unmarshal keyset: %w", err)
	}
	return &ks, nil
}

// Marshal serializes the Keyset to JSON.
func (ks *Keyset) Marshal() ([]byte, error) {
	return json.Marshal(ks)
}

// GenerateKey creates a new Ed25519 SigningKey.
func GenerateKey(now time.Time, validity time.Duration) (SigningKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return SigningKey{}, fmt.Errorf("generate ed25519 key: %w", err)
	}
	sum := sha256.Sum256(pub)
	kid := base64.RawURLEncoding.EncodeToString(sum[:16])
	return SigningKey{
		KID:        kid,
		PrivateKey: []byte(priv),
		PublicKey:  []byte(pub),
		CreatedAt:  now.UTC(),
		NotAfter:   now.UTC().Add(validity),
	}, nil
}

// EnsureActive ensures there is an active, non-expired signing key, rotating if needed,
// and prunes retired keys past the overlap window.
func (ks *Keyset) EnsureActive(now time.Time, validity, overlap time.Duration) (bool, error) {
	now = now.UTC()
	changed := ks.prune(now, overlap)

	active, ok := ks.ActiveKey()
	if !ok || !now.Before(active.NotAfter) {
		if err := ks.rotateLocked(now, validity); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// Rotate forces a key rotation, marking the current active key as retired (for overlap)
// and pruning any keys past the overlap window.
func (ks *Keyset) Rotate(now time.Time, validity, overlap time.Duration) error {
	now = now.UTC()
	ks.prune(now, overlap)
	return ks.rotateLocked(now, validity)
}

func (ks *Keyset) rotateLocked(now time.Time, validity time.Duration) error {
	for i := range ks.Keys {
		if ks.Keys[i].KID == ks.ActiveKID && ks.Keys[i].RetiredAt == nil {
			t := now
			ks.Keys[i].RetiredAt = &t
		}
	}
	next, err := GenerateKey(now, validity)
	if err != nil {
		return err
	}
	ks.Keys = append(ks.Keys, next)
	ks.ActiveKID = next.KID
	return nil
}

func (ks *Keyset) prune(now time.Time, overlap time.Duration) bool {
	kept := ks.Keys[:0]
	changed := false
	for _, k := range ks.Keys {
		if k.RetiredAt != nil && now.Sub(*k.RetiredAt) > overlap {
			changed = true
			continue
		}
		kept = append(kept, k)
	}
	ks.Keys = kept
	return changed
}

// ActiveKey returns the currently active SigningKey.
func (ks *Keyset) ActiveKey() (SigningKey, bool) {
	for _, k := range ks.Keys {
		if k.KID == ks.ActiveKID && k.RetiredAt == nil {
			return k, true
		}
	}
	return SigningKey{}, false
}

// JWKS returns the public JSON Web Key Set for all keys currently in the keyset.
func (ks *Keyset) JWKS() jose.JSONWebKeySet {
	jwks := jose.JSONWebKeySet{
		Keys: make([]jose.JSONWebKey, 0, len(ks.Keys)),
	}
	for _, k := range ks.Keys {
		if len(k.PublicKey) != ed25519.PublicKeySize {
			continue
		}
		jwks.Keys = append(jwks.Keys, jose.JSONWebKey{
			Key:       ed25519.PublicKey(k.PublicKey),
			KeyID:     k.KID,
			Algorithm: string(jose.EdDSA),
			Use:       "sig",
		})
	}
	return jwks
}

// CredentialClaims defines the claims in an operator-minted A2A credential JWT.
type CredentialClaims struct {
	jwt.Claims
	Namespace      string `json:"kubeadp.io/namespace"`
	ServiceAccount string `json:"kubeadp.io/serviceaccount"`
}

// SignCredential mints a short-lived EdDSA-signed JWT for the verified principal.
func (ks *Keyset) SignCredential(sub, namespace, saName, audience string, ttl time.Duration, now time.Time) (string, time.Time, error) {
	active, ok := ks.ActiveKey()
	if !ok {
		return "", time.Time{}, errors.New("no active signing key")
	}
	if len(active.PrivateKey) != ed25519.PrivateKeySize {
		return "", time.Time{}, errors.New("invalid active private key")
	}
	now = now.UTC()
	exp := now.Add(ttl)

	jtiBytes := make([]byte, 16)
	if _, err := rand.Read(jtiBytes); err != nil {
		return "", time.Time{}, fmt.Errorf("generate jti: %w", err)
	}

	opts := (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", active.KID)
	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.EdDSA,
		Key:       ed25519.PrivateKey(active.PrivateKey),
	}, opts)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("create signer: %w", err)
	}

	claims := CredentialClaims{
		Claims: jwt.Claims{
			Issuer:    DefaultIssuer,
			Subject:   sub,
			Audience:  jwt.Audience{audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Expiry:    jwt.NewNumericDate(exp),
			ID:        hex.EncodeToString(jtiBytes),
		},
		Namespace:      namespace,
		ServiceAccount: saName,
	}

	token, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign jwt: %w", err)
	}
	return token, exp, nil
}

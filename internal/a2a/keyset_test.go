// Copyright Contributors to the kubeadp project

package a2a

import (
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestKeyset_RotationOverlapAndPrune(t *testing.T) {
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	ks := &Keyset{}

	changed, err := ks.EnsureActive(now, 24*time.Hour, 2*time.Hour)
	if err != nil || !changed {
		t.Fatalf("expected initial key generation, changed=%v err=%v", changed, err)
	}
	firstKID := ks.ActiveKID

	// Sign a token with the first key.
	tok1, _, err := ks.SignCredential("system:serviceaccount:ns1:agent-a", "ns1", "agent-a", DefaultMeshAudience, 5*time.Minute, now)
	if err != nil {
		t.Fatalf("sign credential: %v", err)
	}

	// Rotate at +25h: first key is retired but still within 2h overlap.
	t1 := now.Add(25 * time.Hour)
	changed, err = ks.EnsureActive(t1, 24*time.Hour, 2*time.Hour)
	if err != nil || !changed {
		t.Fatalf("expected rotation, changed=%v err=%v", changed, err)
	}
	if ks.ActiveKID == firstKID {
		t.Fatalf("expected new active kid after rotation")
	}

	jwks := ks.JWKS()
	if len(jwks.Keys) != 2 {
		t.Fatalf("expected 2 keys in JWKS during overlap, got %d", len(jwks.Keys))
	}

	// Verify tok1 against the JWKS using the retired key.
	parsed, err := jwt.ParseSigned(tok1, []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil {
		t.Fatalf("parse tok1: %v", err)
	}
	var claims CredentialClaims
	if err := parsed.Claims(jwks.Key(firstKID)[0], &claims); err != nil {
		t.Fatalf("verify tok1 against overlap key: %v", err)
	}

	// Advance past overlap (+3h after retirement): first key should be pruned.
	t2 := t1.Add(3 * time.Hour)
	changed, err = ks.EnsureActive(t2, 24*time.Hour, 2*time.Hour)
	if err != nil || !changed {
		t.Fatalf("expected prune, changed=%v err=%v", changed, err)
	}
	if len(ks.JWKS().Keys) != 1 {
		t.Fatalf("expected 1 key after overlap prune, got %d", len(ks.JWKS().Keys))
	}
}

// Copyright Contributors to the KubeOpenCode project

package oidc

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// unverifiedIssuer reads the "iss" claim of a JWT without verifying it. It is
// only used to route a token to the right verifier.
func unverifiedIssuer(token string) (string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if json.Unmarshal(payload, &c) != nil || c.Iss == "" {
		return "", false
	}
	return c.Iss, true
}

func gcm(secret []byte) (cipher.AEAD, error) {
	key := sha256.Sum256(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// seal encrypts and authenticates v for use in a cookie, with the first secret.
func seal(secrets [][]byte, v any) (string, error) {
	secret := secrets[0]
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	aead, err := gcm(secret)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, nil)), nil
}

// open reverses seal, trying every secret (rotation).
func open(secrets [][]byte, s string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	for _, secret := range secrets {
		aead, err := gcm(secret)
		if err != nil {
			continue
		}
		if len(raw) < aead.NonceSize() {
			return errors.New("short cookie")
		}
		plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
		if err != nil {
			continue
		}
		return json.Unmarshal(plain, v)
	}
	return errors.New("cookie not valid")
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

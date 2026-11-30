// Copyright Contributors to the KubeOpenCode project

package oidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"golang.org/x/oauth2"
)

// A failed code exchange must reach the provider once: a second attempt with another client
// authentication style would see a consumed single-use code and hide the real error.
func TestExchangeFailureIsNotRetried(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"not_allowed","error_description":"Offline tokens not allowed"}`))
	}))
	defer srv.Close()
	f := newFakeIssuer(t)
	for name, secret := range map[string]string{"public": "", "confidential": "s3cret"} {
		hits.Store(0)
		p := testProvider(t, f, func(c *Config) { c.ClientSecret = secret })
		if err := p.ensure(context.Background()); err != nil {
			t.Fatal(err)
		}
		cfg := *p.oauth
		cfg.Endpoint.TokenURL = srv.URL
		_, err := cfg.Exchange(context.Background(), "code")
		if err == nil || !isOfflineRefused(err) {
			t.Fatalf("%s: err = %v, want the offline refusal", name, err)
		}
		if hits.Load() != 1 {
			t.Fatalf("%s: token endpoint hit %d times, want 1", name, hits.Load())
		}
		if (secret == "") != (cfg.Endpoint.AuthStyle == oauth2.AuthStyleInParams) {
			t.Fatalf("%s: auth style %v", name, cfg.Endpoint.AuthStyle)
		}
	}
}

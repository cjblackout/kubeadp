// Copyright Contributors to the kubeadp project

package main

import (
	"testing"
)

func TestResolveDefaultImageFlag(t *testing.T) {
	t.Run("unset flag and env", func(t *testing.T) {
		got, set, err := resolveDefaultImageFlag("default-agent-image", "", false, "KUBEADP_TEST_DEFAULT_AGENT_IMAGE")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if set || got != "" {
			t.Fatalf("got (%q, %v), want (\"\", false)", got, set)
		}
	})

	t.Run("valid flag value", func(t *testing.T) {
		const want = "registry.example.org/kubeadp-agent@sha256:abcdef"
		got, set, err := resolveDefaultImageFlag("default-agent-image", want, true, "KUBEADP_TEST_DEFAULT_AGENT_IMAGE")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !set || got != want {
			t.Fatalf("got (%q, %v), want (%q, true)", got, set, want)
		}
	})

	t.Run("empty flag value rejected", func(t *testing.T) {
		if _, _, err := resolveDefaultImageFlag("default-agent-image", "", true, "KUBEADP_TEST_DEFAULT_AGENT_IMAGE"); err == nil {
			t.Fatal("expected error for empty flag value, got nil")
		}
	})

	t.Run("malformed flag value without slash rejected", func(t *testing.T) {
		if _, _, err := resolveDefaultImageFlag("default-agent-image", "kubeadp-agent:latest", true, "KUBEADP_TEST_DEFAULT_AGENT_IMAGE"); err == nil {
			t.Fatal("expected error for image without '/', got nil")
		}
	})

	t.Run("valid env value when flag unset", func(t *testing.T) {
		const want = "registry.example.org/kubeadp-agent:2026.12.2"
		t.Setenv("KUBEADP_TEST_DEFAULT_AGENT_IMAGE", want)
		got, set, err := resolveDefaultImageFlag("default-agent-image", "", false, "KUBEADP_TEST_DEFAULT_AGENT_IMAGE")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !set || got != want {
			t.Fatalf("got (%q, %v), want (%q, true)", got, set, want)
		}
	})

	t.Run("malformed env value rejected", func(t *testing.T) {
		t.Setenv("KUBEADP_TEST_DEFAULT_AGENT_IMAGE", "not-a-valid-ref")
		if _, _, err := resolveDefaultImageFlag("default-agent-image", "", false, "KUBEADP_TEST_DEFAULT_AGENT_IMAGE"); err == nil {
			t.Fatal("expected error for malformed env value, got nil")
		}
	})

	t.Run("flag wins over env", func(t *testing.T) {
		t.Setenv("KUBEADP_TEST_DEFAULT_AGENT_IMAGE", "registry.example.org/from-env:1")
		const want = "registry.example.org/from-flag:2"
		got, set, err := resolveDefaultImageFlag("default-agent-image", want, true, "KUBEADP_TEST_DEFAULT_AGENT_IMAGE")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !set || got != want {
			t.Fatalf("got (%q, %v), want (%q, true)", got, set, want)
		}
	})
}

func TestControllerDefaultImageFlagsRegistered(t *testing.T) {
	if controllerCmd.Flags().Lookup("default-agent-image") == nil {
		t.Errorf("expected controller flag --default-agent-image to be registered")
	}
	if controllerCmd.Flags().Lookup("default-executor-image") != nil {
		t.Errorf("expected removed controller flag --default-executor-image not to be registered")
	}
}

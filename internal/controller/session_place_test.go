// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"regexp"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestPlaceSession(t *testing.T) {
	ctx := context.Background()
	agent := testProjectAgent("shop", "many", "notes")
	shop := testProject("shop", "web")
	shop.Spec.Repos[0].BaseBranch = "develop"
	c := fake.NewClientBuilder().WithScheme(kubeadpTestScheme(t)).
		WithObjects(agent, shop, testProject("many", "a", "b"), testProject("notes")).Build()
	session := func(project string) *kubeadpv1alpha1.AgentSession {
		return &kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "fix", Namespace: "ns"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{Project: project},
		}
	}

	t.Run("new session", func(t *testing.T) {
		s := session("shop")
		if changed, err := placeSession(ctx, c, agent, s, "/workspace"); err != nil || !changed {
			t.Fatalf("changed = %v, err = %v", changed, err)
		}
		id := s.Status.ID
		if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(id) {
			t.Fatalf("id = %q", id)
		}
		got := renderSupervisorSession(agent, s, "/workspace")
		if got.Workdir != "/workspace/shop/sessions/"+id || got.Repository == nil ||
			*got.Repository != (supervisorRepository{Key: "shop/web", Branch: "session/" + id, BaseBranch: "develop"}) {
			t.Fatalf("rendered = %+v, repository = %+v", got, got.Repository)
		}

		// A Project that changes later does not move the session.
		s.Spec.Project = "shop"
		if changed, err := placeSession(ctx, c, testProjectAgent(), s, "/workspace"); err != nil || changed {
			t.Fatalf("second time: changed = %v, err = %v", changed, err)
		}

		other := session("shop")
		if _, err := placeSession(ctx, c, agent, other, "/workspace"); err != nil {
			t.Fatal(err)
		}
		if other.Status.ID == id || SessionID(other) == SessionID(s) {
			t.Fatal("a session of the same name must get its own id and conversation")
		}
	})

	t.Run("named repository and branch", func(t *testing.T) {
		s := session("many")
		if _, err := placeSession(ctx, c, agent, s, "/workspace"); !errors.Is(err, errRepositoryRequired) || sessionPlaced(s) {
			t.Fatalf("err = %v, status = %+v", err, s.Status)
		}
		s.Spec.Repository, s.Spec.BaseBranch = "b", "next"
		if _, err := placeSession(ctx, c, agent, s, "/workspace"); err != nil || s.Status.Repository != "b" || s.Status.BaseBranch != "next" {
			t.Fatalf("err = %v, status = %+v", err, s.Status)
		}
	})

	t.Run("project without repositories", func(t *testing.T) {
		s := session("notes")
		if _, err := placeSession(ctx, c, agent, s, "/workspace"); err != nil || sessionRepository(s).Key != "notes/notes" {
			t.Fatalf("err = %v, status = %+v", err, s.Status)
		}
	})

	// The folder, the conversation and the configuration of a session of
	// 2026.12.1 stay as they are; it only gets an id.
	t.Run("session of 2026.12.1", func(t *testing.T) {
		s := session("many")
		before := SessionConfigHash(agent, s, "/workspace")
		s.Status.WorkDir = "/workspace/sessions/fix"
		conversation := SessionID(s)
		if changed, err := placeSession(ctx, c, agent, s, "/workspace"); err != nil || !changed || s.Status.ID == "" {
			t.Fatalf("changed = %v, err = %v, status = %+v", changed, err, s.Status)
		}
		if got := SessionConfigHash(agent, s, "/workspace"); got != before || SessionID(s) != conversation ||
			SessionWorkDir("/workspace", s) != "/workspace/sessions/fix" || sessionRepository(s) != nil {
			t.Fatalf("the session changed: %+v", renderSupervisorSession(agent, s, "/workspace"))
		}
	})

	t.Run("clone of an address of its own", func(t *testing.T) {
		s := session("many")
		s.Spec.Repo = &kubeadpv1alpha1.SessionRepo{URL: "https://example.com/r.git"}
		if _, err := placeSession(ctx, c, agent, s, "/workspace"); err != nil || s.Status.WorkDir != "/workspace/sessions/fix" || sessionRepository(s) != nil {
			t.Fatalf("err = %v, status = %+v", err, s.Status)
		}
	})
}

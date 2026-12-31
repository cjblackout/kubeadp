// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"

	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// sessionRepositoryFeature is the daemon capability that creates the
// repository of a session.
const sessionRepositoryFeature = "session.repository"

// newRunID returns a random id of the form the worker gives to jobs.
func newRunID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// sessionPlaced reports whether the folder of the session is decided.
func sessionPlaced(s *kubeadpv1alpha1.AgentSession) bool {
	return s.Status.WorkDir != ""
}

// sessionWaitsForFolder reports whether the session has no folder yet. The
// engine ties a conversation to the folder it starts in, so such a session
// stays out of the start configuration of the pod.
func sessionWaitsForFolder(s *kubeadpv1alpha1.AgentSession) bool {
	return !sessionPlaced(s) && s.Spec.Repo == nil
}

// sessionHasProjectFolder reports whether the session lies in the folder of its
// Project. Sessions of 2026.12.1 and sessions with spec.repo lie in
// <workspaceDir>/sessions/<name>.
func sessionHasProjectFolder(s *kubeadpv1alpha1.AgentSession) bool {
	return sessionPlaced(s) && s.Status.ID != "" && path.Base(s.Status.WorkDir) == s.Status.ID
}

// SessionWorkDir returns the folder of a session in the Agent pod.
func SessionWorkDir(workspaceDir string, s *kubeadpv1alpha1.AgentSession) string {
	if sessionHasProjectFolder(s) {
		return path.Join(workspaceDir, s.Spec.Project, sessionsDirName, s.Status.ID)
	}
	return path.Join(workspaceDir, sessionsDirName, s.Name)
}

// placeSession decides once where a session lives and which repository it gets.
// The result is in the status, so a later change of the Project does not move
// the session. It reports whether the status changed.
func placeSession(ctx context.Context, reader client.Reader, agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession, workspaceDir string) (bool, error) {
	changed := false
	if s.Status.ID == "" {
		s.Status.ID = newRunID()
		changed = true
	}
	if sessionPlaced(s) {
		return changed, nil
	}
	if s.Spec.Repo != nil {
		s.Status.WorkDir = SessionWorkDir(workspaceDir, s)
		return true, nil
	}
	repository, baseBranch, err := resolveProjectRepository(ctx, reader, agent, s.Namespace, s.Spec.Project, s.Spec.Repository)
	if err != nil {
		return changed, err
	}
	if s.Spec.BaseBranch != "" {
		baseBranch = s.Spec.BaseBranch
	}
	s.Status.WorkDir = path.Join(workspaceDir, s.Spec.Project, sessionsDirName, s.Status.ID)
	s.Status.Repository = repository
	s.Status.Branch = "session/" + s.Status.ID
	s.Status.BaseBranch = baseBranch
	return true, nil
}

// sessionRepository is the repository of the session for the daemon.
func sessionRepository(s *kubeadpv1alpha1.AgentSession) *supervisorRepository {
	if !sessionHasProjectFolder(s) || s.Status.Repository == "" {
		return nil
	}
	return &supervisorRepository{
		Key:        RepositoryKey(s.Spec.Project, s.Status.Repository),
		Branch:     s.Status.Branch,
		BaseBranch: s.Status.BaseBranch,
	}
}

func sessionPlaceMessage(err error) string {
	return fmt.Sprintf("The session has no repository: %v", err)
}

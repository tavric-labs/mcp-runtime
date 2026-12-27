package runtimeapi

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"mcp-runtime-api/internal/k8sstore"
	runtimeaccess "mcp-runtime-api/internal/runtimeapi/access"
)

func (s *AccessService) grantVisibleToPrincipal(ctx context.Context, grant k8sstore.MCPAccessGrant) bool {
	p, ok := principalFromContext(ctx)
	return !ok || principalCanReadGrantSubject(p, grant)
}

func (s *AccessService) sessionVisibleToPrincipal(ctx context.Context, session k8sstore.MCPAgentSession) bool {
	p, ok := principalFromContext(ctx)
	return !ok || principalCanReadSessionSubject(p, session)
}

func principalCanReadGrantSubject(p principal, grant k8sstore.MCPAccessGrant) bool {
	if p.Role == roleAdmin {
		return true
	}
	if team, ok := p.TeamForNamespace(grant.Namespace); ok && team.Role == teamRoleOwner {
		return true
	}
	subject := grant.Spec.Subject
	if subject.HumanID != "" && string(subject.HumanID) != p.UserID() {
		return false
	}
	if subject.TeamID != "" {
		for _, team := range p.Teams {
			if team.ID == string(subject.TeamID) {
				return true
			}
		}
		return false
	}
	return subject.HumanID != "" && string(subject.HumanID) == p.UserID()
}

func principalCanReadSessionSubject(p principal, session k8sstore.MCPAgentSession) bool {
	if p.Role == roleAdmin {
		return true
	}
	if team, ok := p.TeamForNamespace(session.Namespace); ok && team.Role == teamRoleOwner {
		return true
	}
	return session.Spec.Subject.HumanID != "" && string(session.Spec.Subject.HumanID) == p.UserID()
}

func (s *AccessService) grantDisabledForApply(ctx context.Context, req accessGrantRequest) (bool, error) {
	if req.Disabled != nil {
		return *req.Disabled, nil
	}
	existing, err := s.accessMgr.GetGrant(ctx, req.Name, runtimeaccess.DefaultAccessNamespace(req.Namespace))
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return existing.Spec.Disabled, nil
}

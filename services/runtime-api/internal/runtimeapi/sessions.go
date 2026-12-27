package runtimeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"mcp-runtime-api/internal/k8sstore"
	runtimeaccess "mcp-runtime-api/internal/runtimeapi/access"
	mcpaccess "mcp-runtime/pkg/access"
	"mcp-runtime/pkg/k8sclient"
)

type accessSessionRequest = mcpaccess.SessionApplyRequest

type accessSessionPatchRequest struct {
	Revoked *bool `json:"revoked,omitempty"`
}

// HandleRuntimeSessions lists and applies platform sessions within the caller's allowed namespace scope.
func (s *AccessService) HandleRuntimeSessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleRuntimeSessionList(w, r)
	case http.MethodPost:
		s.handleRuntimeSessionApply(w, r)
	default:
		w.Header().Set("allow", "GET, POST")
		writeAccessError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

// HandleSessionItemPath handles GET, DELETE, PATCH, and legacy revoke or unrevoke actions for one MCPAgentSession.
func (s *AccessService) HandleSessionItemPath(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ns, name, err := runtimeaccess.ExtractNamespacedPath(r.URL.Path, "/api/runtime/sessions/", 2)
		if err != nil {
			writeAccessError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.handleSessionGet(w, r, ns, name)
		return
	case http.MethodDelete:
		ns, name, err := runtimeaccess.ExtractNamespacedResourceDelete(r, "/api/runtime/sessions/")
		if err != nil {
			writeAccessError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.handleSessionDelete(w, r, ns, name)
		return
	case http.MethodPatch:
		ns, name, err := runtimeaccess.ExtractNamespacedPath(r.URL.Path, "/api/runtime/sessions/", 2)
		if err != nil {
			writeAccessError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.handleSessionPatch(w, r, ns, name)
		return
	case http.MethodPost:
		s.handleSessionPostTogglePath(w, r)
		return
	default:
		w.Header().Set("allow", "GET, POST, PATCH, DELETE")
		writeAccessError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

func (s *AccessService) handleSessionGet(w http.ResponseWriter, r *http.Request, namespace, name string) {
	if s.accessMgr == nil {
		writeAccessError(w, http.StatusServiceUnavailable, "kubernetes not available")
		return
	}
	namespace, err := s.scopedNamespaceForPrincipal(r.Context(), namespace)
	if err != nil {
		writeAccessError(w, http.StatusForbidden, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	session, err := s.accessMgr.GetSession(ctx, name, namespace)
	if err != nil {
		code, msg := k8sclient.HTTPStatusFromK8sError(err)
		writeAccessError(w, code, msg)
		return
	}
	if !s.sessionVisibleToPrincipal(ctx, *session) {
		writeAccessError(w, http.StatusForbidden, "forbidden server")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": k8sstore.ToSessionSummary(*session)})
}

func (s *AccessService) handleSessionDelete(w http.ResponseWriter, r *http.Request, namespace, name string) {
	if s.accessMgr == nil {
		writeAccessError(w, http.StatusServiceUnavailable, "kubernetes not available")
		return
	}
	namespace, err := s.scopedAccessWriteNamespaceForPrincipal(r.Context(), namespace)
	if err != nil {
		writeAccessError(w, http.StatusForbidden, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	session, err := s.accessMgr.GetSession(ctx, name, namespace)
	if err != nil {
		code, msg := k8sclient.HTTPStatusFromK8sError(err)
		log.Printf("delete session %s/%s failed before authz (status=%d): %v", namespace, name, code, err)
		writeAccessError(w, code, fmt.Sprintf("failed to delete session: %s", msg))
		return
	}
	allowed, err := s.canAdministerAccessServerRef(ctx, namespace, session.Spec.ServerRef)
	if err != nil {
		log.Printf("delete session %s/%s authz lookup failed: %v", namespace, name, err)
		writeAccessError(w, http.StatusInternalServerError, "failed to verify server reference")
		return
	}
	if !allowed {
		writeAccessError(w, http.StatusForbidden, "forbidden server")
		return
	}
	if err := s.accessMgr.DeleteSession(ctx, name, namespace); err != nil {
		code, msg := k8sclient.HTTPStatusFromK8sError(err)
		log.Printf("delete session %s/%s failed (status=%d): %v", namespace, name, code, err)
		writeAccessError(w, code, fmt.Sprintf("failed to delete session: %s", msg))
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":   true,
		"name":      name,
		"namespace": namespace,
	})
}

func (s *AccessService) handleSessionPatch(w http.ResponseWriter, r *http.Request, namespace, name string) {
	if s.accessMgr == nil {
		writeAccessError(w, http.StatusServiceUnavailable, "kubernetes not available")
		return
	}

	namespace, nsErr := s.scopedAccessWriteNamespaceForPrincipal(r.Context(), namespace)
	if nsErr != nil {
		writeAccessError(w, http.StatusForbidden, nsErr.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	session, err := s.accessMgr.GetSession(ctx, name, namespace)
	if err != nil {
		code, msg := k8sclient.HTTPStatusFromK8sError(err)
		writeAccessError(w, code, msg)
		return
	}
	allowed, err := s.canAdministerAccessServerRef(ctx, namespace, session.Spec.ServerRef)
	if err != nil {
		log.Printf("patch session %s/%s authz lookup failed: %v", namespace, name, err)
		writeAccessError(w, http.StatusInternalServerError, "failed to verify server reference")
		return
	}
	if !allowed {
		writeAccessError(w, http.StatusForbidden, "forbidden server")
		return
	}

	var req accessSessionPatchRequest
	r.Body = http.MaxBytesReader(w, r.Body, accessApplyMaxBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyDecodeError(w, err)
		return
	}
	if req.Revoked == nil {
		writeAccessError(w, http.StatusBadRequest, "revoked is required")
		return
	}
	s.handleSessionStateChange(w, ctx, namespace, name, *req.Revoked)
}

// handleSessionPostTogglePath handles legacy POST /api/runtime/sessions/{namespace}/{name}/revoke|unrevoke.
func (s *AccessService) handleSessionPostTogglePath(w http.ResponseWriter, r *http.Request) {
	params, err := runtimeaccess.ExtractSessionActionParams(r, "/api/runtime/sessions/")
	if err != nil {
		if errors.Is(err, runtimeaccess.ErrMethodNotAllowed) {
			writeAccessError(w, http.StatusMethodNotAllowed, err.Error())
		} else {
			writeAccessError(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	revoke := !runtimeaccess.IsActionEnabled(params.Action)
	s.handleSessionToggle(w, r, params.Namespace, params.Name, revoke)
}

func (s *AccessService) handleSessionToggle(w http.ResponseWriter, r *http.Request, namespace, name string, revoke bool) {
	if s.accessMgr == nil {
		writeAccessError(w, http.StatusServiceUnavailable, "kubernetes not available")
		return
	}

	namespace, nsErr := s.scopedAccessWriteNamespaceForPrincipal(r.Context(), namespace)
	if nsErr != nil {
		writeAccessError(w, http.StatusForbidden, nsErr.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	session, err := s.accessMgr.GetSession(ctx, name, namespace)
	if err != nil {
		code, msg := k8sclient.HTTPStatusFromK8sError(err)
		writeAccessError(w, code, msg)
		return
	}
	allowed, err := s.canAdministerAccessServerRef(ctx, namespace, session.Spec.ServerRef)
	if err != nil {
		log.Printf("toggle session %s/%s authz lookup failed: %v", namespace, name, err)
		writeAccessError(w, http.StatusInternalServerError, "failed to verify server reference")
		return
	}
	if !allowed {
		writeAccessError(w, http.StatusForbidden, "forbidden server")
		return
	}

	s.handleSessionStateChange(w, ctx, namespace, name, revoke)
}

func (s *AccessService) handleSessionStateChange(w http.ResponseWriter, ctx context.Context, namespace, name string, revoke bool) {
	var updateErr error
	if revoke {
		updateErr = s.accessMgr.RevokeSession(ctx, name, namespace)
	} else {
		updateErr = s.accessMgr.UnrevokeSession(ctx, name, namespace)
	}
	if updateErr != nil {
		writeAccessError(w, http.StatusInternalServerError, "failed to update session")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":   true,
		"name":      name,
		"namespace": namespace,
		"revoked":   revoke,
	})
}

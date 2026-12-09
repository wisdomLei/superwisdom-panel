package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/deploy"
)

const uploadReadTimeout = 10 * time.Minute

type approveDeploymentRequest struct {
	ServiceID     string `json:"serviceId"`
	PackageSHA256 string `json:"packageSha256"`
}

type rejectDeploymentRequest struct {
	Reason string `json:"reason,omitempty"`
}

type createDeploymentTokenRequest struct {
	ServiceID string `json:"serviceId"`
	Label     string `json:"label,omitempty"`
}

func (s *Server) registerDeploymentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/agent/deployments", s.agentUploadDeployment)
	mux.HandleFunc("GET /api/agent/deployments/{jobId}", s.agentGetDeployment)

	mux.HandleFunc("GET /api/deployments", s.listDeployments)
	mux.HandleFunc("GET /api/deployments/{jobId}", s.getDeployment)
	mux.HandleFunc("POST /api/deployments/{jobId}/approve", s.approveDeployment)
	mux.HandleFunc("POST /api/deployments/{jobId}/reject", s.rejectDeployment)
	mux.HandleFunc("GET /api/deployment-tokens", s.listDeploymentTokens)
	mux.HandleFunc("POST /api/deployment-tokens", s.createDeploymentToken)
	mux.HandleFunc("DELETE /api/deployment-tokens/{tokenId}", s.revokeDeploymentToken)
}

func (s *Server) agentUploadDeployment(writer http.ResponseWriter, request *http.Request) {
	if s.deployment == nil {
		writeError(writer, http.StatusServiceUnavailable, "deployment_disabled", "部署功能未启用")
		return
	}
	serviceID := strings.TrimSpace(request.Header.Get("X-SuperWisdom-Service-ID"))
	token, ok := bearerToken(request)
	if !ok {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "缺少部署令牌")
		return
	}
	if _, err := s.deployment.AuthenticateToken(token, serviceID); err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	if request.Header.Get("Content-Type") != "application/zip" {
		writeError(writer, http.StatusUnsupportedMediaType, "zip_required", "发布包必须使用 application/zip")
		return
	}
	packageHash := strings.TrimSpace(request.Header.Get("X-SuperWisdom-Package-SHA256"))
	if !looksLikeSHA256(packageHash) {
		writeError(writer, http.StatusBadRequest, "invalid_hash", "请求必须提供发布包的 SHA-256")
		return
	}
	if err := http.NewResponseController(writer).SetReadDeadline(time.Now().Add(uploadReadTimeout)); err != nil &&
		!errors.Is(err, http.ErrNotSupported) {
		s.internalError(writer, request, err)
		return
	}
	limit := s.deployment.PackageMaxBytes()
	request.Body = http.MaxBytesReader(writer, request.Body, limit+1)
	job, err := s.deployment.Upload(
		context.WithoutCancel(request.Context()),
		serviceID,
		packageHash,
		"deploy-token",
		request.Body,
	)
	if err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	writer.Header().Set("Location", "/api/agent/deployments/"+job.ID)
	writeJSON(writer, http.StatusCreated, job)
}

func (s *Server) agentGetDeployment(writer http.ResponseWriter, request *http.Request) {
	if s.deployment == nil {
		writeError(writer, http.StatusServiceUnavailable, "deployment_disabled", "部署功能未启用")
		return
	}
	serviceID := strings.TrimSpace(request.Header.Get("X-SuperWisdom-Service-ID"))
	token, ok := bearerToken(request)
	if !ok {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "缺少部署令牌")
		return
	}
	if _, err := s.deployment.AuthenticateToken(token, serviceID); err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	job, err := s.deployment.GetJobForService(request.PathValue("jobId"), serviceID)
	if err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, job)
}

func (s *Server) listDeployments(writer http.ResponseWriter, request *http.Request) {
	if _, ok := s.requireDeploymentAdmin(writer, request, false); !ok {
		return
	}
	items := s.deployment.ListJobs()
	serviceID := strings.ToLower(strings.TrimSpace(request.URL.Query().Get("serviceId")))
	if serviceID != "" {
		filtered := items[:0]
		for _, item := range items {
			if strings.EqualFold(item.ServiceID, serviceID) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	writeJSON(writer, http.StatusOK, map[string]any{"deployments": items})
}

func (s *Server) getDeployment(writer http.ResponseWriter, request *http.Request) {
	if _, ok := s.requireDeploymentAdmin(writer, request, false); !ok {
		return
	}
	job, err := s.deployment.GetJob(request.PathValue("jobId"))
	if err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, job)
}

func (s *Server) approveDeployment(writer http.ResponseWriter, request *http.Request) {
	session, ok := s.requireDeploymentAdmin(writer, request, true)
	if !ok {
		return
	}
	if s.deploymentActive(writer) {
		return
	}
	if !requireJSON(writer, request) {
		return
	}
	var payload approveDeploymentRequest
	if err := decodeJSONBody(writer, request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", "批准请求格式不正确")
		return
	}
	job, err := s.deployment.Approve(
		context.WithoutCancel(request.Context()),
		request.PathValue("jobId"),
		payload.ServiceID,
		payload.PackageSHA256,
		session.Username,
		remoteIP(request),
	)
	if err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusAccepted, job)
}

func (s *Server) rejectDeployment(writer http.ResponseWriter, request *http.Request) {
	session, ok := s.requireDeploymentAdmin(writer, request, true)
	if !ok {
		return
	}
	if !requireJSON(writer, request) {
		return
	}
	var payload rejectDeploymentRequest
	if err := decodeJSONBody(writer, request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", "拒绝请求格式不正确")
		return
	}
	job, err := s.deployment.Reject(
		request.PathValue("jobId"),
		session.Username,
		remoteIP(request),
		payload.Reason,
	)
	if err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, job)
}

func (s *Server) listDeploymentTokens(writer http.ResponseWriter, request *http.Request) {
	if _, ok := s.requireDeploymentAdmin(writer, request, false); !ok {
		return
	}
	items := s.deployment.ListTokens(request.URL.Query().Get("serviceId"))
	writeJSON(writer, http.StatusOK, map[string]any{"tokens": items})
}

func (s *Server) createDeploymentToken(writer http.ResponseWriter, request *http.Request) {
	session, ok := s.requireDeploymentAdmin(writer, request, true)
	if !ok {
		return
	}
	if !requireJSON(writer, request) {
		return
	}
	var payload createDeploymentTokenRequest
	if err := decodeJSONBody(writer, request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", "令牌请求格式不正确")
		return
	}
	token, err := s.deployment.CreateToken(
		payload.ServiceID,
		payload.Label,
		session.Username,
		remoteIP(request),
	)
	if err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	writer.Header().Set("Cache-Control", "no-store")
	writeJSON(writer, http.StatusCreated, token)
}

func (s *Server) revokeDeploymentToken(writer http.ResponseWriter, request *http.Request) {
	session, ok := s.requireDeploymentAdmin(writer, request, true)
	if !ok {
		return
	}
	if err := s.deployment.RevokeToken(
		request.PathValue("tokenId"),
		session.Username,
		remoteIP(request),
	); err != nil {
		s.writeDeployError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) requireDeploymentAdmin(
	writer http.ResponseWriter,
	request *http.Request,
	write bool,
) (authSession, bool) {
	if s.deployment == nil {
		writeError(writer, http.StatusServiceUnavailable, "deployment_disabled", "部署功能未启用")
		return authSession{}, false
	}
	session, authenticated := s.auth.Authenticate(request)
	if !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return authSession{}, false
	}
	if write && !requireCSRF(writer, request) {
		return authSession{}, false
	}
	return authSession{Username: session.Username}, true
}

type authSession struct {
	Username string
}

func (s *Server) deploymentActive(writer http.ResponseWriter) bool {
	if s.deployment == nil || !s.deployment.DeploymentActive() {
		return false
	}
	writeError(writer, http.StatusConflict, "deployment_active", "部署正在执行，暂时不能修改服务")
	return true
}

func (s *Server) writeDeployError(writer http.ResponseWriter, request *http.Request, err error) {
	var deployErr *deploy.Error
	if !errors.As(err, &deployErr) {
		s.internalError(writer, request, err)
		return
	}
	status := http.StatusBadRequest
	switch deployErr.Code {
	case "authentication_required", "invalid_token", "token_expired":
		status = http.StatusUnauthorized
	case "token_scope", "protected":
		status = http.StatusForbidden
	case "deployment_not_found", "token_not_found":
		status = http.StatusNotFound
	case "deployment_busy", "deployment_active", "deployment_not_ready",
		"stale_deployment", "service_conflict", "manifest_conflict", "install_conflict",
		"install_root_mismatch", "service_unavailable", "unsafe_cleanup_path":
		status = http.StatusConflict
	case "state_write_failed":
		status = http.StatusInternalServerError
	case "deployment_disabled":
		status = http.StatusServiceUnavailable
	case "package_expired":
		status = http.StatusGone
	}
	var job *deploy.Job
	if deployErr.Job != nil {
		copy := *deployErr.Job
		job = &copy
	}
	writeJSON(writer, status, errorResponse{
		Error:      deployErr.Message,
		Code:       deployErr.Code,
		Deployment: job,
	})
}

func bearerToken(request *http.Request) (string, bool) {
	value := strings.TrimSpace(request.Header.Get("Authorization"))
	if len(value) < 8 || !strings.EqualFold(value[:7], "Bearer ") {
		return "", false
	}
	token := strings.TrimSpace(value[7:])
	return token, token != ""
}

func looksLikeSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, character := range value {
		if (character < '0' || character > '9') &&
			(character < 'a' || character > 'f') &&
			(character < 'A' || character > 'F') {
			return false
		}
	}
	return true
}

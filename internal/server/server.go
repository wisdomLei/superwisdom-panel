package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/contract"
	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/auth"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/deploy"
	"github.com/wisdomLei/superwisdom-panel/internal/management"
	"github.com/wisdomLei/superwisdom-panel/internal/version"
)

//go:embed web/*
var webFiles embed.FS

type Options struct {
	Catalog    *Catalog
	Auth       *auth.Manager
	Audit      *audit.Logger
	Management management.Service
	Deployment *deploy.Manager
	Logger     *slog.Logger
}

type Server struct {
	catalog    *Catalog
	auth       *auth.Manager
	audit      *audit.Logger
	management management.Service
	deployment *deploy.Manager
	logger     *slog.Logger
	handler    http.Handler
	started    time.Time
}

type sessionResponse struct {
	Authenticated  bool   `json:"authenticated"`
	Username       string `json:"username,omitempty"`
	ControlEnabled bool   `json:"controlEnabled"`
	CanLogin       bool   `json:"canLogin"`
	DeployEnabled  bool   `json:"deployEnabled"`
	Version        string `json:"version"`
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type actionResponse struct {
	ID      string         `json:"id"`
	Action  string         `json:"action"`
	Status  control.Status `json:"status"`
	Message string         `json:"message"`
	Warning string         `json:"warning,omitempty"`
}

type errorResponse struct {
	Error      string                         `json:"error"`
	Code       string                         `json:"code,omitempty"`
	Operation  *management.OperationInfo      `json:"operation,omitempty"`
	Deletion   *management.RetiredDeletionJob `json:"deletion,omitempty"`
	Deployment *deploy.Job                    `json:"deployment,omitempty"`
}

func New(options Options) (*Server, error) {
	if options.Catalog == nil {
		return nil, errors.New("catalog is required")
	}
	if options.Auth == nil {
		return nil, errors.New("authentication manager is required")
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Catalog.ControlEnabled() {
		if !options.Auth.Enabled() {
			return nil, errors.New("control cannot be enabled without an admin password")
		}
		if options.Audit == nil || !options.Audit.Enabled() {
			return nil, errors.New("control cannot be enabled without an audit log")
		}
	}

	server := &Server{
		catalog:    options.Catalog,
		auth:       options.Auth,
		audit:      options.Audit,
		management: options.Management,
		deployment: options.Deployment,
		logger:     options.Logger,
		started:    time.Now().UTC(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", server.index)
	mux.HandleFunc("GET /assets/{name}", server.asset)
	mux.HandleFunc("GET /healthz", server.healthz)

	mux.HandleFunc("GET /api/healthz", server.healthz)
	mux.HandleFunc("GET /api/session", server.getSession)
	mux.HandleFunc("POST /api/login", server.login)
	mux.HandleFunc("POST /api/logout", server.logout)
	mux.HandleFunc("GET /api/services", server.listServices)
	mux.HandleFunc("POST /api/services/{id}/actions/{action}", server.serviceAction)
	mux.HandleFunc("GET /api/services/{id}/management", server.serviceManagement)
	mux.HandleFunc("GET /api/services/{id}/logs", server.serviceLogs)
	mux.HandleFunc("GET /api/services/{id}/cleanup", server.cleanupPreview)
	mux.HandleFunc("POST /api/services/{id}/cleanup", server.cleanupApply)
	mux.HandleFunc("POST /api/services/{id}/uninstall", server.uninstallService)
	mux.HandleFunc("GET /api/retired-services", server.listRetiredServices)
	mux.HandleFunc("GET /api/retired-services/{key}", server.retiredService)
	mux.HandleFunc("POST /api/retired-services/{key}/delete", server.deleteRetiredService)
	mux.HandleFunc("GET /api/retired-deletions/{jobId}", server.retiredDeletion)
	server.registerDeploymentRoutes(mux)

	mux.HandleFunc("GET /contract", server.contractPage)
	mux.HandleFunc("GET /contract/v1", server.contractPage)
	mux.HandleFunc("GET /contract/v1/{name}", server.contractFile)
	mux.HandleFunc("/", server.notFound)

	server.handler = server.recoverPanic(server.securityHeaders(server.logRequests(mux)))
	return server, nil
}

func (s *Server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	s.handler.ServeHTTP(writer, request)
}

func (s *Server) index(writer http.ResponseWriter, request *http.Request) {
	data, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		s.internalError(writer, request, err)
		return
	}
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(data)
}

func (s *Server) asset(writer http.ResponseWriter, request *http.Request) {
	names := map[string]string{
		"app.css":     "text/css; charset=utf-8",
		"app.js":      "text/javascript; charset=utf-8",
		"favicon.svg": "image/svg+xml",
		"theme.js":    "text/javascript; charset=utf-8",
	}
	name := request.PathValue("name")
	contentType, ok := names[name]
	if !ok {
		http.NotFound(writer, request)
		return
	}
	data, err := webFiles.ReadFile("web/" + name)
	if err != nil {
		s.internalError(writer, request, err)
		return
	}
	writer.Header().Set("Content-Type", contentType)
	writer.Header().Set("Cache-Control", "no-cache")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(data)
}

func (s *Server) healthz(writer http.ResponseWriter, _ *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": version.Version,
		"uptime":  time.Since(s.started).Round(time.Second).String(),
	})
}

func (s *Server) getSession(writer http.ResponseWriter, request *http.Request) {
	session, authenticated := s.auth.Authenticate(request)
	response := sessionResponse{
		Authenticated:  authenticated,
		ControlEnabled: s.catalog.ControlEnabled(),
		CanLogin:       s.auth.Enabled(),
		DeployEnabled:  s.deployment != nil,
		Version:        version.Version,
	}
	if authenticated {
		response.Username = session.Username
	}
	writeJSON(writer, http.StatusOK, response)
}

func (s *Server) login(writer http.ResponseWriter, request *http.Request) {
	if !requireCSRF(writer, request) {
		return
	}
	if !s.auth.Enabled() {
		writeError(writer, http.StatusServiceUnavailable, "login_disabled", "登录尚未配置")
		return
	}
	if !requireJSON(writer, request) {
		return
	}
	var payload loginRequest
	if err := decodeJSONBody(writer, request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", "登录请求格式不正确")
		return
	}
	token, session, err := s.auth.Login(remoteKey(request), payload.Username, payload.Password)
	switch {
	case errors.Is(err, auth.ErrRateLimited):
		writer.Header().Set("Retry-After", "120")
		writeError(writer, http.StatusTooManyRequests, "rate_limited", "登录失败次数过多，请稍后再试")
		return
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(writer, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
		return
	case err != nil:
		s.internalError(writer, request, err)
		return
	}

	maxAge := int(time.Until(session.Expires).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(writer, &http.Cookie{
		Name:     auth.CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		Expires:  session.Expires,
		HttpOnly: true,
		Secure:   s.secureCookie(request),
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(writer, http.StatusOK, sessionResponse{
		Authenticated:  true,
		Username:       session.Username,
		ControlEnabled: s.catalog.ControlEnabled(),
		CanLogin:       true,
		DeployEnabled:  s.deployment != nil,
		Version:        version.Version,
	})
}

func (s *Server) logout(writer http.ResponseWriter, request *http.Request) {
	if !requireCSRF(writer, request) {
		return
	}
	if cookie, err := request.Cookie(auth.CookieName); err == nil {
		s.auth.Logout(cookie.Value)
	}
	http.SetCookie(writer, &http.Cookie{
		Name:     auth.CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		Secure:   s.secureCookie(request),
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listServices(writer http.ResponseWriter, request *http.Request) {
	force := request.URL.Query().Get("refresh") == "1"
	snapshot := s.catalog.Get(request.Context(), force)
	writeJSON(writer, http.StatusOK, snapshot)
}

func (s *Server) serviceAction(writer http.ResponseWriter, request *http.Request) {
	if !requireCSRF(writer, request) {
		return
	}
	if s.deploymentActive(writer) {
		return
	}
	if !s.catalog.ControlEnabled() {
		writeError(writer, http.StatusForbidden, "control_disabled", "控制功能未启用")
		return
	}
	session, authenticated := s.auth.Authenticate(request)
	if !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}

	action, err := control.ParseAction(request.PathValue("action"))
	if err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_action", "不支持的服务操作")
		return
	}
	id := request.PathValue("id")
	item, _, found := s.catalog.FindManifest(id)
	if !found {
		writeError(writer, http.StatusNotFound, "service_not_found", "没有找到该服务")
		return
	}
	if item.Control.Type != "windows-service" || !s.catalog.ControlEnabled() {
		writeError(writer, http.StatusForbidden, "service_not_controllable", "该服务不支持面板启停")
		return
	}
	if !item.HasAction(string(action)) {
		writeError(writer, http.StatusForbidden, "action_not_allowed", "清单未授权该操作")
		return
	}

	attempt := audit.Event{
		Actor:       session.Username,
		RemoteIP:    remoteIP(request),
		Action:      string(action),
		ServiceID:   item.ID,
		ServiceName: item.Name,
		Result:      "attempted",
	}
	if err := s.audit.Write(attempt); err != nil {
		s.logger.Error("write audit attempt", "error", err, "service", item.ID, "action", action)
		writeError(writer, http.StatusInternalServerError, "audit_failed", "审计日志不可写，已拒绝操作")
		return
	}

	base := context.WithoutCancel(request.Context())
	timeout := s.catalog.ActionTimeout(item)
	status, executeErr := s.catalog.Manager().Execute(base, item.Control.Target, action, timeout)
	s.catalog.Invalidate()

	resultEvent := attempt
	resultEvent.Action = string(action)
	if executeErr != nil {
		resultEvent.Result = "failed"
		resultEvent.Message = executeErr.Error()
	} else {
		resultEvent.Result = "succeeded"
	}
	auditErr := s.audit.Write(resultEvent)
	if auditErr != nil {
		s.logger.Error("write audit result", "error", auditErr, "service", item.ID, "action", action)
	}
	if executeErr != nil {
		writeJSON(writer, http.StatusConflict, errorResponse{
			Error: fmt.Sprintf("操作失败：%s", executeErr.Error()),
			Code:  "action_failed",
		})
		return
	}

	response := actionResponse{
		ID:      item.ID,
		Action:  string(action),
		Status:  status,
		Message: actionMessage(action, item.Name),
	}
	if auditErr != nil {
		response.Warning = "操作已完成，但结果未能写入审计日志，请检查日志目录权限"
	}
	writeJSON(writer, http.StatusOK, response)
}

func (s *Server) serviceManagement(writer http.ResponseWriter, request *http.Request) {
	if _, authenticated := s.auth.Authenticate(request); !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "management_unavailable", "目录管理功能未配置")
		return
	}
	refreshSize := request.URL.Query().Get("refreshSize") == "1"
	info, err := s.management.Info(request.Context(), request.PathValue("id"), refreshSize)
	if err != nil {
		s.writeManagementError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, info)
}

func (s *Server) serviceLogs(writer http.ResponseWriter, request *http.Request) {
	if _, authenticated := s.auth.Authenticate(request); !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "management_unavailable", "目录管理功能未配置")
		return
	}
	page, err := s.management.Logs(
		request.Context(),
		request.PathValue("id"),
		request.URL.Query().Get("file"),
	)
	if err != nil {
		s.writeManagementError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, page)
}

func (s *Server) uninstallService(writer http.ResponseWriter, request *http.Request) {
	session, authenticated := s.auth.Authenticate(request)
	if !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}
	if !requireCSRF(writer, request) {
		return
	}
	if s.deploymentActive(writer) {
		return
	}
	if !s.catalog.ControlEnabled() {
		writeError(writer, http.StatusForbidden, "control_disabled", "控制功能未启用")
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "management_unavailable", "目录管理功能未配置")
		return
	}
	if !requireJSON(writer, request) {
		return
	}
	var payload management.UninstallRequest
	if err := decodeJSONBody(writer, request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", "卸载请求格式不正确")
		return
	}

	result, err := s.management.Uninstall(
		context.WithoutCancel(request.Context()),
		request.PathValue("id"),
		payload,
		session.Username,
		remoteIP(request),
	)
	s.catalog.Invalidate()
	if err != nil {
		s.writeManagementError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) listRetiredServices(writer http.ResponseWriter, request *http.Request) {
	if _, authenticated := s.auth.Authenticate(request); !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "management_unavailable", "目录管理功能未配置")
		return
	}
	retired, err := s.management.Retired(request.Context())
	if err != nil {
		s.writeManagementError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, retired)
}

func (s *Server) retiredService(writer http.ResponseWriter, request *http.Request) {
	if _, authenticated := s.auth.Authenticate(request); !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "management_unavailable", "目录管理功能未配置")
		return
	}
	retired, err := s.management.RetiredInfo(request.Context(), request.PathValue("key"))
	if err != nil {
		s.writeManagementError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, retired)
}

func (s *Server) deleteRetiredService(writer http.ResponseWriter, request *http.Request) {
	session, authenticated := s.auth.Authenticate(request)
	if !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}
	if !requireCSRF(writer, request) {
		return
	}
	if s.deploymentActive(writer) {
		return
	}
	if !s.catalog.ControlEnabled() {
		writeError(writer, http.StatusForbidden, "control_disabled", "控制功能未启用")
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "management_unavailable", "目录管理功能未配置")
		return
	}
	if !requireJSON(writer, request) {
		return
	}
	var payload management.RetiredDeleteRequest
	if err := decodeJSONBody(writer, request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", "永久删除请求格式不正确")
		return
	}

	job, err := s.management.StartRetiredDelete(
		context.WithoutCancel(request.Context()),
		request.PathValue("key"),
		payload,
		session.Username,
		remoteIP(request),
	)
	if err != nil {
		s.writeManagementError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusAccepted, job)
}

func (s *Server) retiredDeletion(writer http.ResponseWriter, request *http.Request) {
	if _, authenticated := s.auth.Authenticate(request); !authenticated {
		writeError(writer, http.StatusUnauthorized, "authentication_required", "请先登录")
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "management_unavailable", "目录管理功能未配置")
		return
	}
	job, err := s.management.RetiredDeletion(request.Context(), request.PathValue("jobId"))
	if err != nil {
		s.writeManagementError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, job)
}

func (s *Server) writeManagementError(writer http.ResponseWriter, request *http.Request, err error) {
	var operationErr *management.Error
	if !errors.As(err, &operationErr) {
		s.internalError(writer, request, err)
		return
	}
	status := http.StatusInternalServerError
	switch operationErr.Code {
	case "service_not_found", "management_not_configured",
		"retired_not_found", "retired_deletion_not_found", "logs_not_configured":
		status = http.StatusNotFound
	case "protected", "uninstall_not_allowed":
		status = http.StatusForbidden
	case "unsafe_log_path":
		status = http.StatusBadRequest
	case "stale_snapshot", "operation_conflict", "uninstall_unavailable",
		"uninstall_failed", "archive_failed", "uninstall_rolled_back", "needs_attention",
		"retired_delete_conflict", "retired_delete_unavailable", "unsafe_retired_path",
		"cleanup_blocked":
		status = http.StatusConflict
	case "cleanup_unavailable":
		status = http.StatusServiceUnavailable
	case "unsafe_directory":
		status = http.StatusConflict
	}
	writeJSON(writer, status, errorResponse{
		Error:     operationErr.Message,
		Code:      operationErr.Code,
		Operation: operationErr.Operation,
		Deletion:  operationErr.Deletion,
	})
}

func (s *Server) contractPage(writer http.ResponseWriter, request *http.Request) {
	data, err := webFiles.ReadFile("web/contract.html")
	if err != nil {
		s.internalError(writer, request, err)
		return
	}
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-cache")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(data)
}

func (s *Server) contractFile(writer http.ResponseWriter, request *http.Request) {
	name := request.PathValue("name")
	if name == "template.zip" {
		data, err := contract.TemplateZip()
		if err != nil {
			s.internalError(writer, request, err)
			return
		}
		writer.Header().Set("Content-Type", "application/zip")
		writer.Header().Set("Content-Disposition", `attachment; filename="superwisdom-contract-v1.zip"`)
		writer.Header().Set("Cache-Control", "public, max-age=3600")
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write(data)
		return
	}
	if path.Base(name) != name || !contractFileAllowed(name) {
		http.NotFound(writer, request)
		return
	}
	data, err := contract.FS.ReadFile(path.Join("v1", name))
	if err != nil {
		http.NotFound(writer, request)
		return
	}
	contentType := mime.TypeByExtension(path.Ext(name))
	if name == "version" {
		contentType = "text/plain; charset=utf-8"
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	writer.Header().Set("Content-Type", contentType)
	writer.Header().Set("Cache-Control", "public, max-age=300")
	writer.Header().Set("Content-Length", strconv.Itoa(len(data)))
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write(data)
}

func (s *Server) notFound(writer http.ResponseWriter, request *http.Request) {
	if strings.HasPrefix(request.URL.Path, "/api/") {
		writeError(writer, http.StatusNotFound, "not_found", "接口不存在")
		return
	}
	http.NotFound(writer, request)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("X-Frame-Options", "DENY")
		writer.Header().Set("Referrer-Policy", "no-referrer")
		writer.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if s.secureCookie(request) {
			writer.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(writer, request)
	})
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		started := time.Now()
		recorder := &statusRecorder{ResponseWriter: writer, status: http.StatusOK}
		next.ServeHTTP(recorder, request)
		s.logger.Info("http request",
			"method", request.Method,
			"path", request.URL.Path,
			"status", recorder.status,
			"duration_ms", time.Since(started).Milliseconds(),
			"remote_ip", remoteIP(request),
		)
	})
}

func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.Error("panic handling request", "panic", recovered, "path", request.URL.Path)
				writeError(writer, http.StatusInternalServerError, "internal_error", "服务器内部错误")
			}
		}()
		next.ServeHTTP(writer, request)
	})
}

func (s *Server) internalError(writer http.ResponseWriter, request *http.Request, err error) {
	s.logger.Error("request failed", "error", err, "path", request.URL.Path)
	writeError(writer, http.StatusInternalServerError, "internal_error", "服务器内部错误")
}

func (s *Server) secureCookie(request *http.Request) bool {
	if request.TLS != nil {
		return true
	}
	if isLoopbackAddress(request.RemoteAddr) &&
		strings.EqualFold(request.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}

func requireCSRF(writer http.ResponseWriter, request *http.Request) bool {
	if request.Header.Get("X-SuperWisdom-CSRF") != "1" {
		writeError(writer, http.StatusForbidden, "csrf_failed", "请求缺少安全标记")
		return false
	}
	return true
}

func requireJSON(writer http.ResponseWriter, request *http.Request) bool {
	contentType := request.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "application/json" {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required", "请求必须使用 application/json")
		return false
	}
	return true
}

func decodeJSONBody(writer http.ResponseWriter, request *http.Request, target any) error {
	request.Body = http.MaxBytesReader(writer, request.Body, 8<<10)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("request body must contain one JSON value")
	}
	return nil
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func writeError(writer http.ResponseWriter, status int, code, message string) {
	writeJSON(writer, status, errorResponse{Error: message, Code: code})
}

func remoteIP(request *http.Request) string {
	if isLoopbackAddress(request.RemoteAddr) {
		if forwarded := request.Header.Get("X-Forwarded-For"); forwarded != "" {
			parts := strings.Split(forwarded, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				candidate := strings.TrimSpace(parts[i])
				if ip := net.ParseIP(candidate); ip != nil {
					return ip.String()
				}
			}
		}
	}
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err == nil {
		return host
	}
	return request.RemoteAddr
}

func remoteKey(request *http.Request) string {
	return remoteIP(request)
}

func isLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func contractFileAllowed(name string) bool {
	allowed := map[string]bool{
		"README.md":                        true,
		"superwisdom.deploy.schema.json":   true,
		"superwisdom.deploy.template.json": true,
		"openapi.json":                     true,
		"schema.json":                      true,
		"template.json":                    true,
		"version":                          true,
		"winsw-template.xml":               true,
	}
	return allowed[name]
}

func actionMessage(action control.Action, name string) string {
	switch action {
	case control.ActionStart:
		return name + " 已启动"
	case control.ActionStop:
		return name + " 已停止"
	case control.ActionRestart:
		return name + " 已重启"
	default:
		return "操作已完成"
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

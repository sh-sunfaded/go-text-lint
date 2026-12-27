package main

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/sh-sunfaded/go-text-lint/internal/service"
)

type inspectOptions struct {
	MinConfidence float64  `json:"min_confidence"`
	Types         []string `json:"types"`
	// AI set to false skips the AI provider for this request.
	AI *bool `json:"ai"`
}

func (o inspectOptions) request() service.InspectRequest {
	return service.InspectRequest{
		MinConfidence: o.MinConfidence,
		Types:         o.Types,
		NoAI:          o.AI != nil && !*o.AI,
	}
}

type inspectBody struct {
	Text *string `json:"text"`
	inspectOptions
}

type inspectFileBody struct {
	Path string `json:"path"`
	inspectOptions
}

type dictBody struct {
	Term    string `json:"term"`
	Type    string `json:"type"`
	Correct string `json:"correct"`
}

// decodeJSON reads the request body into v. It writes the error response
// and returns false on failure.
func decodeJSON(c *gin.Context, v any) bool {
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			abortError(c, http.StatusRequestEntityTooLarge, "request body is too large")
		case errors.Is(err, io.EOF):
			abortError(c, http.StatusBadRequest, "request body is empty")
		default:
			abortError(c, http.StatusBadRequest, "invalid JSON: "+err.Error())
		}
		return false
	}
	return true
}

// serviceError maps service errors to HTTP statuses.
func serviceError(c *gin.Context, log *slog.Logger, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidInput):
		abortError(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrFileAccessOff), errors.Is(err, service.ErrOutsideRoot):
		abortError(c, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrNotFound):
		abortError(c, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrTooLarge):
		abortError(c, http.StatusRequestEntityTooLarge, err.Error())
	default:
		log.Error("request failed", "path", c.Request.URL.Path, "error", err)
		abortError(c, http.StatusInternalServerError, "internal error")
	}
}

// handlerInspect is POST /inspect.
func handlerInspect(svc *service.Service, log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body inspectBody
		if !decodeJSON(c, &body) {
			return
		}
		if body.Text == nil {
			abortError(c, http.StatusBadRequest, `"text" is required`)
			return
		}
		res, err := svc.InspectText(c.Request.Context(), *body.Text, body.request())
		if err != nil {
			serviceError(c, log, err)
			return
		}
		c.JSON(http.StatusOK, res)
	}
}

// handlerInspectFile is POST /inspect-file.
func handlerInspectFile(svc *service.Service, log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body inspectFileBody
		if !decodeJSON(c, &body) {
			return
		}
		res, err := svc.InspectFile(c.Request.Context(), body.Path, body.request())
		if err != nil {
			serviceError(c, log, err)
			return
		}
		c.JSON(http.StatusOK, res)
	}
}

// handlerGetDict is GET /dict.
func handlerGetDict(svc *service.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, svc.Dict())
	}
}

// handlerUpdateDict is POST /dict (behind authMiddleware).
func handlerUpdateDict(svc *service.Service, log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body dictBody
		if !decodeJSON(c, &body) {
			return
		}
		e, err := svc.AddTerm(body.Term, body.Type, body.Correct)
		if err != nil && e.Term == "" {
			serviceError(c, log, err)
			return
		}
		resp := gin.H{"success": true, "entry": e}
		if err != nil {
			log.Warn("dictionary term not persisted", "error", err)
			resp["warning"] = err.Error()
		}
		log.Info("dictionary term added", "term", e.Term, "type", e.Type)
		c.JSON(http.StatusCreated, resp)
	}
}

// handlerHealth is GET /health.
func handlerHealth(svc *service.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":       "ok",
			"version":      svc.Version,
			"ai_provider":  svc.AIName,
			"dict_entries": svc.Linter.Table().Len(),
		})
	}
}

// newRouter builds the HTTP API. mcpHandler may be nil.
func newRouter(cfg Config, svc *service.Service, mcpHandler http.Handler, log *slog.Logger) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery(), requestLogger(log), bodyLimit(cfg.MaxBodyBytes))

	r.POST("/inspect", handlerInspect(svc, log))
	r.POST("/inspect-file", handlerInspectFile(svc, log))
	r.GET("/dict", handlerGetDict(svc))
	r.POST("/dict", authMiddleware(cfg.AdminToken), handlerUpdateDict(svc, log))
	r.GET("/health", handlerHealth(svc))
	if mcpHandler != nil {
		r.Any("/mcp", gin.WrapH(mcpHandler))
	}
	r.NoRoute(func(c *gin.Context) { abortError(c, http.StatusNotFound, "not found") })
	return r
}

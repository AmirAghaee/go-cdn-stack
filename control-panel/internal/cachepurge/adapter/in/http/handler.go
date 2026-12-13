package httpapi

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"time"

	purge "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cachepurge/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	"github.com/gin-gonic/gin"
)

const apiTimeout = 10 * time.Second

type Handler struct {
	service *purge.Service
}

type operationDTO struct {
	ID        string      `json:"id"`
	Hostname  string      `json:"hostname"`
	URI       string      `json:"uri,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
	Targets   []targetDTO `json:"targets"`
}

type targetDTO struct {
	EdgeID string `json:"edge_id"`
	State  string `json:"state"`
}

type edgeOperationDTO struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	URI      string `json:"uri"`
}

func Register(admin, edge *gin.RouterGroup, service *purge.Service) {
	handler := &Handler{service: service}
	admin.POST("", handler.create)
	admin.GET("", handler.recent)
	admin.GET("/:operation", handler.get)
	edge.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	edge.GET("", handler.outstanding)
	edge.PUT("/:operation", handler.acknowledge)
}

func (h *Handler) create(c *gin.Context) {
	var input struct {
		Scope string `json:"scope"`
		URL   string `json:"url"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	err := c.ShouldBindJSON(&input)
	if err != nil || (input.Scope != "hostname" && input.Scope != "url") ||
		(input.Scope == "url") != (input.URL != "") {
		fail(c, purge.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), apiTimeout)
	defer cancel()
	op, err := h.service.Create(ctx, c.Param("id"), input.URL)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, toDTO(op))
}

func (h *Handler) recent(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), apiTimeout)
	defer cancel()
	operations, err := h.service.Recent(ctx, c.Param("id"))
	if err != nil {
		fail(c, err)
		return
	}
	results := make([]operationDTO, 0, len(operations))
	for _, op := range operations {
		results = append(results, toDTO(op))
	}
	c.JSON(http.StatusOK, results)
}

func (h *Handler) get(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), apiTimeout)
	defer cancel()
	op, err := h.service.Get(ctx, c.Param("id"), c.Param("operation"))
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, toDTO(op))
}

func (h *Handler) outstanding(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), apiTimeout)
	defer cancel()
	operations, err := h.service.Outstanding(ctx, c.GetHeader("X-Edge-ID"))
	if err != nil {
		fail(c, err)
		return
	}
	results := make([]edgeOperationDTO, 0, len(operations))
	for _, op := range operations {
		results = append(results, edgeOperationDTO{ID: op.ID, Hostname: op.Hostname, URI: op.URI})
	}
	c.JSON(http.StatusOK, results)
}

func (h *Handler) acknowledge(c *gin.Context) {
	var input struct {
		State string `json:"state" binding:"required"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	id := c.Param("operation")
	if _, err := hex.DecodeString(id); len(id) != 32 || err != nil {
		fail(c, purge.ErrInvalid)
		return
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		fail(c, purge.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), apiTimeout)
	defer cancel()
	if err := h.service.Acknowledge(ctx, c.GetHeader("X-Edge-ID"), id, input.State); err != nil {
		fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func toDTO(op purge.Operation) operationDTO {
	result := operationDTO{ID: op.ID, Hostname: op.Hostname, URI: op.URI, CreatedAt: op.CreatedAt, Targets: make([]targetDTO, 0, len(op.Targets))}
	for _, target := range op.Targets {
		result.Targets = append(result.Targets, targetDTO{EdgeID: target.EdgeID, State: target.State})
	}
	return result
}

func fail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, purge.ErrInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": "specify a hostname purge or an HTTP(S) URL belonging to this CDN"})
	case errors.Is(err, purge.ErrMissing), errors.Is(err, cdn.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "cache purge resource not found"})
	case errors.Is(err, purge.ErrNoEdges):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "no cache purge edges are configured"})
	default:
		slog.Error("cache purge request failed", "method", c.Request.Method, "route", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "cache purge request failed"})
	}
}

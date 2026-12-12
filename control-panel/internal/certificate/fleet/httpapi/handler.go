package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet"
	"github.com/gin-gonic/gin"
)

const nodeContextKey = "certificate-node"

func Register(admin, delivery *gin.RouterGroup, service *fleet.Service) {
	admin.GET("/certificates", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		status, err := service.Status(ctx)
		if err != nil {
			respond(c, err)
			return
		}
		nodes := []gin.H{}
		for _, node := range status.Nodes {
			nodes = append(nodes, gin.H{"id": node.ID, "public_ip": node.PublicIP, "region": node.Region, "seen_at": node.SeenAt, "online": node.Online})
		}
		items := []gin.H{}
		for _, job := range status.Certificates {
			message := ""
			if job.Status == "failed" {
				message = "Check authoritative DNS and ACME configuration. Issuance will retry."
			}
			items = append(items, gin.H{"hostname": job.Host, "status": job.Status, "version": job.Version, "expiry": job.Expiry, "warning": job.Warning, "edges": job.States, "message": message})
		}
		c.JSON(http.StatusOK, gin.H{"nodes": nodes, "certificates": items})
	})
	admin.POST("/certificates", func(c *gin.Context) {
		var req struct {
			Host string `json:"hostname"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil {
			respond(c, fleet.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		if err := service.Request(ctx, req.Host); err != nil {
			respond(c, err)
			return
		}
		c.Status(http.StatusAccepted)
	})
	delivery.POST("/enroll", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var req struct {
			Credential string `json:"credential"`
			PublicIP   string `json:"public_ip"`
			Region     string `json:"region"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
		if c.ShouldBindJSON(&req) != nil {
			respond(c, fleet.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		if err := service.Enroll(ctx, c.GetHeader("X-Edge-ID"), req.Credential, bearer(c), fleet.Location{PublicIP: req.PublicIP, Region: req.Region}); err != nil {
			respond(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	private := delivery.Group("", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		node, err := service.Authenticate(ctx, c.GetHeader("X-Edge-ID"), bearer(c))
		cancel()
		if err != nil {
			respond(c, err)
			c.Abort()
			return
		}
		c.Set(nodeContextKey, node)
		c.Next()
	})
	private.GET("", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		jobs, err := service.Manifest(ctx)
		if err != nil {
			respond(c, err)
			return
		}
		items := []gin.H{}
		for _, job := range jobs {
			items = append(items, gin.H{"hostname": job.Host, "version": job.Version})
		}
		c.JSON(http.StatusOK, items)
	})
	private.GET("/:host/:version", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		bundle, err := service.Bundle(ctx, c.Param("host"), c.Param("version"))
		if err != nil {
			respond(c, err)
			return
		}
		c.Data(http.StatusOK, "application/x-pem-file", bundle)
	})
	private.PUT("/:host/:version", func(c *gin.Context) {
		var req struct {
			Failure   bool   `json:"failure"`
			RouteHash string `json:"route_hash"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
		if c.ShouldBindJSON(&req) != nil {
			respond(c, fleet.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		value := fleet.Activation{Version: c.Param("version"), Failure: req.Failure, RouteHash: req.RouteHash}
		if err := service.Ack(ctx, c.MustGet(nodeContextKey).(fleet.Node), c.Param("host"), value); err != nil {
			respond(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}

func bearer(c *gin.Context) string {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

func respond(c *gin.Context, err error) {
	status, message := http.StatusServiceUnavailable, "certificate service temporarily unavailable"
	switch {
	case errors.Is(err, fleet.ErrInvalid):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, fleet.ErrConflict):
		status, message = http.StatusConflict, err.Error()
	case errors.Is(err, fleet.ErrMissing):
		status, message = http.StatusNotFound, err.Error()
	case errors.Is(err, fleet.ErrUnauthorized):
		status, message = http.StatusUnauthorized, err.Error()
	}
	c.JSON(status, gin.H{"error": message})
}

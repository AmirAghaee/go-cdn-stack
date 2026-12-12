package httpapi

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/netip"
	"sync"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/platform/proxyheaders"
	"github.com/gin-gonic/gin"
)

const (
	streamBufferSize  = 32 * 1024
	cacheStatusHeader = "Cache-Status"
	cacheName         = "go-cdn-edge"
)

var streamBufferPool = sync.Pool{
	New: func() any { return make([]byte, streamBufferSize) },
}

type Service interface {
	Handle(context.Context, cache.Request) cache.Response
}

type Handler struct {
	service        Service
	trustedProxies []netip.Prefix
}

func New(service Service) *Handler { return &Handler{service: service} }

func (h *Handler) Register(router *gin.Engine) {
	router.Any("/*path", h.handle)
}

func (h *Handler) handle(c *gin.Context) {
	clientIP, forwardedFor, scheme := h.forwarding(c.Request)
	header := c.Request.Header.Clone()
	proxyheaders.RemoveForwarding(header)
	response := h.service.Handle(c.Request.Context(), cache.Request{
		Method: c.Request.Method, Host: c.Request.Host, URI: c.Request.URL.RequestURI(),
		Header: header, Body: c.Request.Body, ClientIP: clientIP,
		ForwardedFor: forwardedFor, Scheme: scheme,
	})
	var bytesWritten int64
	streamErr := io.ErrUnexpectedEOF
	defer func() {
		if err := response.Finish(bytesWritten, streamErr); err != nil {
			log.Printf("operation=close_edge_response error=%q", err)
		}
	}()

	responseHeader := proxyheaders.EndToEnd(response.Header)
	responseHeader.Del(cacheStatusHeader)
	for key, values := range responseHeader {
		for _, value := range values {
			c.Writer.Header().Add(key, value)
		}
	}
	if !response.Local {
		switch response.CacheStatus {
		case cache.StatusHit:
			c.Writer.Header().Set(cacheStatusHeader, cacheName+"; hit")
		case cache.StatusMiss:
			c.Writer.Header().Set(cacheStatusHeader, cacheName+"; fwd=miss")
		case cache.StatusBypass:
			c.Writer.Header().Set(cacheStatusHeader, cacheName+"; fwd=bypass")
		}
	}
	c.Status(response.StatusCode)
	c.Writer.Flush()
	if c.Request.Method == http.MethodHead {
		streamErr = nil
		return
	}
	buffer := streamBufferPool.Get().([]byte)
	defer streamBufferPool.Put(buffer)
	bytesWritten, streamErr = io.CopyBuffer(c.Writer, response.Body, buffer)
	if streamErr != nil {
		log.Printf("operation=stream_edge_response error=%q", streamErr)
		panic(http.ErrAbortHandler)
	}
}

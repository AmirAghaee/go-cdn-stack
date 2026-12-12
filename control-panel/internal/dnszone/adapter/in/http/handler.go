package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	cdndomain "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
	"github.com/gin-gonic/gin"
)

type Handler struct{ catalog *application.Catalog }

func New(catalog *application.Catalog) *Handler { return &Handler{catalog: catalog} }

func (h *Handler) Register(group *gin.RouterGroup) {
	group.GET("/dns/zone", h.get)
	group.PUT("/dns/zone", h.edit)
	group.POST("/dns/zone/publish", h.publish)
	group.POST("/dns/zone/rollback", h.rollback)
	group.GET("/dns/zones", h.list)
	group.POST("/dns/zones", h.create)
	group.GET("/dns/zones/:zone", h.get)
	group.PUT("/dns/zones/:zone", h.edit)
	group.DELETE("/dns/zones/:zone", h.delete)
	group.POST("/dns/zones/:zone/publish", h.publish)
	group.POST("/dns/zones/:zone/rollback", h.rollback)
}

type definitionDTO struct {
	Zone        string   `json:"zone"`
	Nameservers []string `json:"nameservers"`
	Deleting    bool     `json:"deleting,omitempty"`
}

func (h *Handler) list(c *gin.Context) {
	zones := h.catalog.Definitions()
	response := make([]definitionDTO, 0, len(zones))
	for _, entry := range zones {
		response = append(response, definitionDTO{Zone: entry.Zone.Name, Nameservers: entry.Zone.Nameservers(), Deleting: entry.Status == application.ZoneDeleting})
	}
	c.JSON(http.StatusOK, response)
}

func (h *Handler) delete(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	respond(c, h.catalog.Delete(ctx, c.Param("zone")))
}

func (h *Handler) create(c *gin.Context) {
	var body struct {
		Name string `json:"name" binding:"required"`
	}
	limitJSON(c)
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a domain name is required"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	zone, err := h.catalog.Create(ctx, body.Name)
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, definitionDTO{Zone: zone.Name, Nameservers: zone.Nameservers()})
}

func (h *Handler) zone(c *gin.Context) (*application.Service, bool) {
	service, err := h.catalog.Zone(c.Param("zone"))
	if err != nil {
		respondError(c, err)
		return nil, false
	}
	return service, true
}

type recordDTO struct {
	Owner       string    `json:"owner"`
	Type        string    `json:"type"`
	TTL         uint32    `json:"ttl"`
	Values      []string  `json:"values"`
	Route       string    `json:"route,omitempty"`
	Proxy       *proxyDTO `json:"proxy,omitempty"`
	ProxyStatus string    `json:"proxy_status,omitempty"`
}

type proxyDTO struct {
	Origin      string              `json:"origin"`
	CacheTTL    uint                `json:"cache_ttl"`
	CacheMode   cdndomain.CacheMode `json:"cache_mode,omitempty"`
	CachePolicy *cachePolicyDTO     `json:"cache_policy,omitempty"`
}

type cachePolicyDTO struct {
	Path        string   `json:"path,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
}

type zoneDTO struct {
	Zone                 string      `json:"zone"`
	DesiredRevision      int64       `json:"desired_revision"`
	ServedRevision       int64       `json:"served_revision"`
	ServedSerial         uint32      `json:"served_serial"`
	PendingRevision      int64       `json:"pending_revision,omitempty"`
	CanRollback          bool        `json:"can_rollback"`
	LastPublicationError string      `json:"last_publication_error"`
	Preparing            bool        `json:"preparing"`
	Records              []recordDTO `json:"records"`
	Answers              []recordDTO `json:"answers"`
}

func (h *Handler) get(c *gin.Context) {
	service, ok := h.zone(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	view, err := service.Get(ctx)
	if err != nil {
		respondError(c, err)
		return
	}
	response := zoneDTO{
		Zone: view.Zone, DesiredRevision: view.State.Desired.Number, ServedRevision: view.State.Published.Number,
		ServedSerial: view.State.Serial, CanRollback: view.State.Previous != nil && view.State.Pending == nil,
		LastPublicationError: view.State.LastError,
		Preparing:            view.State.Preparing,
		Records:              make([]recordDTO, 0, len(view.State.Desired.Records)), Answers: make([]recordDTO, 0, len(view.Answers)),
	}
	if pending := view.State.Pending; pending != nil {
		response.PendingRevision = pending.Revision.Number
	}
	for _, record := range view.State.Desired.Records {
		dto := recordDTO{Owner: record.Owner, Type: record.Type, TTL: record.TTL, Values: record.Values, Route: record.Route}
		dto.ProxyStatus = view.ProxyStatus(record)
		if record.Proxy != nil {
			dto.Proxy = &proxyDTO{Origin: record.Proxy.Origin, CacheTTL: record.Proxy.CacheTTL, CacheMode: record.Proxy.CacheMode, CachePolicy: (*cachePolicyDTO)(record.Proxy.CachePolicy)}
		}
		response.Records = append(response.Records, dto)
	}
	for _, answer := range view.Answers {
		response.Answers = append(response.Answers, recordDTO{Owner: answer.Owner, Type: answer.Type, TTL: answer.TTL, Values: answer.Values})
	}
	c.JSON(http.StatusOK, response)
}

func (h *Handler) edit(c *gin.Context) {
	service, ok := h.zone(c)
	if !ok {
		return
	}
	var body struct {
		Revision int64       `json:"revision" binding:"required,min=1"`
		Records  []recordDTO `json:"records" binding:"required"`
		Publish  bool        `json:"publish"`
	}
	limitJSON(c)
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid DNS record payload"})
		return
	}
	records := make([]domain.RecordSet, 0, len(body.Records))
	for _, record := range body.Records {
		item := domain.RecordSet{Owner: record.Owner, Type: record.Type, TTL: record.TTL, Values: record.Values, Route: record.Route}
		if record.Proxy != nil {
			item.Proxy = &domain.ProxyConfig{Origin: record.Proxy.Origin, CacheTTL: record.Proxy.CacheTTL, CacheMode: record.Proxy.CacheMode, CachePolicy: (*cdndomain.CachePolicy)(record.Proxy.CachePolicy)}
		}
		records = append(records, item)
	}
	timeout := 5 * time.Second
	if body.Publish {
		timeout = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	respond(c, service.SaveRecords(ctx, body.Revision, records, body.Publish))
}

func (h *Handler) publish(c *gin.Context)  { h.revision(c, (*application.Service).Publish) }
func (h *Handler) rollback(c *gin.Context) { h.revision(c, (*application.Service).Rollback) }

func (h *Handler) revision(c *gin.Context, action func(*application.Service, context.Context, int64) error) {
	service, ok := h.zone(c)
	if !ok {
		return
	}
	var body struct {
		Revision int64 `json:"revision" binding:"required,min=1"`
	}
	limitJSON(c)
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a valid DNS revision is required"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	respond(c, action(service, ctx, body.Revision))
}

func limitJSON(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
}

func respond(c *gin.Context, err error) {
	if err == nil {
		c.Status(http.StatusNoContent)
		return
	}
	respondError(c, err)
}

func respondError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, application.ErrZoneMissing):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, application.ErrZoneExists), errors.Is(err, application.ErrProxyDisabled), errors.Is(err, application.ErrZoneDeleting):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, application.ErrDeletePending):
		log.Printf("operation=delete_dns_zone error=%q", err)
		c.JSON(http.StatusAccepted, gin.H{"status": "deleting"})
	case errors.Is(err, application.ErrPreparing):
		c.JSON(http.StatusAccepted, gin.H{"status": "preparing"})
	case errors.Is(err, application.ErrUnready):
		log.Printf("operation=verify_proxied_dns_route error=%q", err)
		c.JSON(http.StatusConflict, gin.H{"error": "the proxied CDN route and its certificate must be ready on the edge"})
	case errors.Is(err, application.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "DNS revision changed or a publication is already pending"})
	case errors.Is(err, application.ErrPublish):
		log.Printf("operation=dns_publish error=%q", err)
		c.JSON(http.StatusAccepted, gin.H{"status": "pending"})
	default:
		log.Printf("operation=dns_zone_api error=%q", err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "DNS management is temporarily unavailable"})
	}
}

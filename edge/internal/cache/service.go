package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"
)

const (
	statusClientClosedRequest = 499
	unknownHostMetricLabel    = "unknown"

	reasonNone               = "none"
	reasonProxyOnly          = "proxy_only"
	reasonRequestCredentials = "request_credentials"
	reasonPathIneligible     = "path_ineligible"
	reasonOriginIneligible   = "origin_ineligible"
)

type CDNStore interface {
	FindByDomain(string) (cdn.CDN, bool)
}

type Store interface {
	Get(string) (Entry, bool)
	Begin(string, EntryMetadata) (PendingEntry, error)
}

type OriginClient interface {
	Fetch(context.Context, OriginRequest) (OriginResponse, error)
}

type Metrics interface {
	RecordRequest(host, method, status string, duration time.Duration)
	RecordCacheResponse(host, outcome, reason string, bytesWritten int64)
	RecordCacheFill(result string)
	RecordOriginRequest(host, status string, duration time.Duration)
	RecordBytesReceived(host string, count int64)
	RecordError(host, kind string)
}

type Service struct {
	cdns          CDNStore
	cache         Store
	origin        OriginClient
	metrics       Metrics
	maxObjectSize int64
	now           func() time.Time
	flights       flightGroup
}

func NewService(cdns CDNStore, store Store, origin OriginClient, metrics Metrics, maxObjectSize int64) *Service {
	return &Service{
		cdns:          cdns,
		cache:         store,
		origin:        origin,
		metrics:       metrics,
		maxObjectSize: maxObjectSize,
		now:           time.Now,
	}
}

func (s *Service) Handle(ctx context.Context, request Request) Response {
	startedAt := s.now()
	host := cdn.NormalizeDomain(request.Host)
	item, ok := s.cdns.FindByDomain(host)
	if !ok {
		s.metrics.RecordError(unknownHostMetricLabel, "unknown_host")
		response := Response{
			StatusCode:  http.StatusBadGateway,
			Header:      map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}},
			Body:        io.NopCloser(strings.NewReader(fmt.Sprintf("Unknown host: %s", request.Host))),
			CacheStatus: statusError,
			Local:       true,
		}
		return s.trackResponse(request, unknownHostMetricLabel, response, startedAt)
	}
	response := s.selectResponse(ctx, request, item)
	return s.trackResponse(request, item.Domain(), response, startedAt)
}

func (s *Service) selectResponse(ctx context.Context, request Request, item cdn.CDN) Response {
	policy := evaluateRequestCachePolicy(request)
	if item.ProxyOnly() || request.Method != http.MethodGet || policy.bypass {
		if policy.onlyIfCached {
			return cacheOnlyMiss()
		}
		response := s.fetch(ctx, request, item, StatusBypass)
		switch {
		case item.ProxyOnly():
			response.reason = reasonProxyOnly
		case policy.credentials:
			response.reason = reasonRequestCredentials
		}
		return response
	}

	if !item.MatchesCachePath(request.URI) {
		if policy.onlyIfCached {
			return cacheOnlyMiss()
		}
		response := s.fetch(ctx, request, item, StatusBypass)
		response.reason = reasonPathIneligible
		return response
	}

	key := cacheKey(item, request.URI, request.Header)
	for {
		if cached, found := s.cache.Get(key); found {
			now := s.now()
			if now.Before(cached.ExpiresAt) {
				header := cloneHeader(cached.Header)
				age := currentAge(now, cached.StoredAt, cached.InitialAge)
				setHeader(header, "Age", strconv.FormatInt(int64(age/time.Second), 10))
				return Response{StatusCode: cached.StatusCode, Header: header, Body: cached.Body, CacheStatus: StatusHit}
			}
			_ = cached.Body.Close()
		}
		if policy.onlyIfCached {
			return cacheOnlyMiss()
		}

		flight, leader := s.flights.join(key)
		if !leader {
			select {
			case <-flight.done:
				continue
			case <-ctx.Done():
				return Response{
					StatusCode:  statusClientClosedRequest,
					Header:      map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}},
					Body:        io.NopCloser(strings.NewReader("Client closed request")),
					CacheStatus: statusError,
					Local:       true,
				}
			}
		}

		originRequestAt := s.now()
		response := s.fetch(ctx, request, item, StatusMiss)
		originResponseAt := s.now()
		if !response.Local {
			freshness, cacheable := cacheFreshness(originRequestAt, originResponseAt, item.CacheTTL(), response, item)
			if !cacheable || (s.maxObjectSize > 0 && responseContentLength(response) > s.maxObjectSize) {
				response.CacheStatus = StatusBypass
				response.reason = reasonOriginIneligible
			} else {
				entry := EntryMetadata{
					StatusCode: response.StatusCode,
					Header:     cloneHeader(response.Header),
					ExpiresAt:  freshness.expiresAt,
					StoredAt:   freshness.storedAt,
					InitialAge: freshness.initialAge,
				}
				pending, err := s.cache.Begin(key, entry)
				response.fillResult = new(string)
				if err != nil {
					*response.fillResult = fillWriteError
				} else {
					response.Body = newCacheFillBody(response.Body, &flightEntry{PendingEntry: pending, group: &s.flights, key: key, flight: flight}, s.maxObjectSize, response.fillResult)
					response.Body = newFlightBody(response.Body, func() { s.flights.finish(key, flight) })
					return response
				}
			}
		}
		s.flights.finish(key, flight)
		return response
	}
}

func cacheOnlyMiss() Response {
	return Response{
		StatusCode:  http.StatusGatewayTimeout,
		Header:      map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}},
		Body:        io.NopCloser(strings.NewReader("Cache cannot satisfy only-if-cached request")),
		CacheStatus: StatusMiss,
		Local:       true,
	}
}

func responseContentLength(response Response) int64 {
	value := firstHeader(response.Header, "Content-Length")
	if value == "" {
		return -1
	}
	size, err := strconv.ParseInt(value, 10, 64)
	if err != nil || size < 0 {
		return -1
	}
	return size
}

func (s *Service) trackResponse(request Request, host string, response Response, startedAt time.Time) Response {
	outcome, reason, status, fillResult := response.CacheStatus, response.reason, strconv.Itoa(response.StatusCode), response.fillResult
	if reason == "" {
		reason = reasonNone
	}
	response.onFinish = func(bytesWritten int64, streamErr error) {
		s.metrics.RecordRequest(host, request.Method, status, s.now().Sub(startedAt))
		s.metrics.RecordCacheResponse(host, outcome, reason, bytesWritten)
		if streamErr != nil {
			s.metrics.RecordError(host, "response_incomplete")
		}
		if fillResult != nil {
			s.metrics.RecordCacheFill(*fillResult)
			if *fillResult == fillWriteError {
				s.metrics.RecordError(host, "cache_write")
			}
		}
	}
	return response
}

func (s *Service) fetch(ctx context.Context, request Request, item cdn.CDN, cacheStatus string) Response {
	startedAt := s.now()
	originResponse, err := s.origin.Fetch(ctx, OriginRequest{
		Method: request.Method, Origin: item.Origin(), URI: request.URI, Host: request.Host,
		Header: cloneHeader(request.Header), Body: request.Body, ClientIP: request.ClientIP,
		ForwardedFor: request.ForwardedFor, Scheme: request.Scheme,
	})
	if err != nil {
		s.metrics.RecordError(item.Domain(), "origin_request")
		s.metrics.RecordOriginRequest(item.Domain(), "error", s.now().Sub(startedAt))
		return Response{
			StatusCode:  http.StatusBadGateway,
			Header:      map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}},
			Body:        io.NopCloser(strings.NewReader("Error forwarding request")),
			CacheStatus: cacheStatus,
			Local:       true,
		}
	}

	status := strconv.Itoa(originResponse.StatusCode)
	originResponse.Body = newMeteredBody(originResponse.Body, func(count int64, err error) {
		s.metrics.RecordOriginRequest(item.Domain(), status, s.now().Sub(startedAt))
		s.metrics.RecordBytesReceived(item.Domain(), count)
		if err != nil && !errors.Is(err, io.EOF) {
			s.metrics.RecordError(item.Domain(), "origin_response")
		}
	})
	header := cloneHeader(originResponse.Header)
	if originResponse.ContentLength >= 0 && firstHeader(header, "Content-Length") == "" {
		header["Content-Length"] = []string{strconv.FormatInt(originResponse.ContentLength, 10)}
	}
	return Response{
		StatusCode:  originResponse.StatusCode,
		Header:      header,
		Body:        originResponse.Body,
		CacheStatus: cacheStatus,
	}
}

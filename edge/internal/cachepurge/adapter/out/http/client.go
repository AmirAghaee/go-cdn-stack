package panelhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/domain"
)

type Client struct {
	base, edgeID, credential string
	http                     *http.Client
}

type operationDTO struct {
	ID       string  `json:"id"`
	Hostname string  `json:"hostname"`
	URI      *string `json:"uri"`
}

func New(base, edgeID, credential string, client *http.Client) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("invalid cache purge control-panel URL")
	}
	return &Client{
		base:   strings.TrimRight(base, "/") + "/edge/v1/cache-purges",
		edgeID: edgeID, credential: credential, http: client,
	}, nil
}

func (c *Client) Outstanding(ctx context.Context) ([]domain.Operation, error) {
	response, err := c.request(ctx, http.MethodGet, "", nil, http.StatusOK)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	// A batch contains at most sixteen 8 KiB URIs, which may expand
	// by up to six times when represented as JSON strings.
	const maxBody = 1 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("read outstanding purges: %w", err)
	}
	var items []operationDTO
	if len(data) > maxBody || json.Unmarshal(data, &items) != nil || items == nil || len(items) > 16 {
		return nil, errors.New("invalid outstanding purge response")
	}
	operations := make([]domain.Operation, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if item.URI == nil {
			return nil, errors.New("outstanding purge operation is missing a URI")
		}
		op := domain.Operation{ID: item.ID, Hostname: item.Hostname, URI: *item.URI}
		if !op.Valid() || seen[op.ID] {
			return nil, errors.New("invalid operation in outstanding purge response")
		}
		seen[op.ID] = true
		operations = append(operations, op)
	}
	return operations, nil
}

func (c *Client) Acknowledge(ctx context.Context, id, state string) error {
	data, err := json.Marshal(struct {
		State string `json:"state"`
	}{State: state})
	if err != nil {
		return fmt.Errorf("encode purge acknowledgement: %w", err)
	}
	response, err := c.request(ctx, http.MethodPut, "/"+url.PathEscape(id), bytes.NewReader(data), http.StatusNoContent)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func (c *Client) request(ctx context.Context, method, path string, body io.Reader, expected int) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, fmt.Errorf("build cache purge request: %w", err)
	}
	req.Header.Set("X-Edge-ID", c.edgeID)
	req.Header.Set("Authorization", "Bearer "+c.credential)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send cache purge request: %w", err)
	}
	if response.StatusCode != expected {
		_ = response.Body.Close()
		return nil, fmt.Errorf("cache purge request returned HTTP %d", response.StatusCode)
	}
	return response, nil
}

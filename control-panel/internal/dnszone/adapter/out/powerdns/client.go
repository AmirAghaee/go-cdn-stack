package powerdns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
)

type Client struct {
	zone     domain.Zone
	endpoint string
	key      string
	address  string
	http     *http.Client
}

type record struct {
	Content  string `json:"content"`
	Disabled bool   `json:"disabled"`
}

type recordSet struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	TTL        uint32   `json:"ttl,omitempty"`
	Records    []record `json:"records,omitempty"`
	ChangeType string   `json:"changetype,omitempty"`
}

type zoneResponse struct {
	Kind       string      `json:"kind"`
	Serial     uint32      `json:"serial"`
	SOAEditAPI string      `json:"soa_edit_api"`
	RRsets     []recordSet `json:"rrsets"`
}

type changeRequest struct {
	RRsets []recordSet `json:"rrsets"`
}

func New(zone domain.Zone, base, key, address string, client *http.Client) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid PowerDNS API URL")
	}
	if key == "" || address == "" {
		return nil, fmt.Errorf("PowerDNS API key and authoritative DNS address are required")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/servers/localhost/zones/" + zone.Name
	return &Client{zone: zone, endpoint: u.String(), key: key, address: address, http: client}, nil
}

func (c *Client) Read(ctx context.Context) (application.ServedZone, error) {
	var response zoneResponse
	if err := c.call(ctx, http.MethodGet, nil, &response); err != nil {
		return application.ServedZone{}, err
	}
	if !strings.EqualFold(response.Kind, "Native") || response.SOAEditAPI != "INCREASE" {
		return application.ServedZone{}, fmt.Errorf("PowerDNS zone must be Native with SOA-EDIT-API INCREASE")
	}
	result := application.ServedZone{Serial: response.Serial}
	foundSOA := false
	for _, set := range response.RRsets {
		answer := domain.Answer{Owner: set.Name, Type: set.Type, TTL: set.TTL}
		for _, data := range set.Records {
			if data.Disabled {
				return application.ServedZone{}, fmt.Errorf("PowerDNS zone contains disabled records")
			}
			answer.Values = append(answer.Values, data.Content)
		}
		if set.Type == "SOA" {
			foundSOA = application.EqualAnswers([]domain.Answer{answer}, []domain.Answer{c.zone.SOA(response.Serial)})
			continue
		}
		result.Answers = append(result.Answers, answer)
	}
	if !foundSOA {
		return application.ServedZone{}, fmt.Errorf("PowerDNS returned an unexpected SOA")
	}
	return result, nil
}

func (c *Client) Replace(ctx context.Context, current application.ServedZone, desired []domain.Answer) error {
	sets := make(map[[2]string]domain.Answer, len(desired))
	request := changeRequest{RRsets: []recordSet{replacement(c.zone.SOA(current.Serial))}}
	for _, answer := range desired {
		sets[[2]string{answer.Owner, answer.Type}] = answer
		request.RRsets = append(request.RRsets, replacement(answer))
	}
	for _, answer := range current.Answers {
		if _, present := sets[[2]string{answer.Owner, answer.Type}]; !present {
			request.RRsets = append(request.RRsets, recordSet{Name: answer.Owner, Type: answer.Type, ChangeType: "DELETE"})
		}
	}
	return c.call(ctx, http.MethodPatch, request, nil)
}

func replacement(answer domain.Answer) recordSet {
	set := recordSet{Name: answer.Owner, Type: answer.Type, TTL: answer.TTL, ChangeType: "REPLACE"}
	for _, value := range answer.Values {
		if answer.Type == "TXT" {
			value = txtForAPI(value)
		}
		set.Records = append(set.Records, record{Content: value})
	}
	return set
}

func txtForAPI(value string) string {
	// The Zones API unescapes quotes and slashes before parsing the TXT rdata.
	// Preserve those escapes through that first pass. Numeric escapes round-trip
	// through the API as-is because PowerDNS re-escapes their decoded bytes.
	var escaped strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+1 < len(value) {
			switch value[i+1] {
			case '\\':
				escaped.WriteString(`\\\\`)
				i++
				continue
			case '"':
				escaped.WriteString(`\\\"`)
				i++
				continue
			}
		}
		escaped.WriteByte(value[i])
	}
	return escaped.String()
}

func (c *Client) call(ctx context.Context, method string, data, result any) error {
	var body io.Reader
	if data != nil {
		payload, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("encode PowerDNS request: %w", err)
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint, body)
	if err != nil {
		return fmt.Errorf("build PowerDNS request: %w", err)
	}
	req.Header.Set("X-API-Key", c.key)
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("PowerDNS %s: %w", method, err)
	}
	defer resp.Body.Close()
	if method == http.MethodPatch && resp.StatusCode == http.StatusUnprocessableEntity {
		return application.ErrRejected
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("PowerDNS %s returned HTTP %d", method, resp.StatusCode)
	}
	if result != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(result); err != nil {
			return fmt.Errorf("decode PowerDNS response: %w", err)
		}
	}
	return nil
}

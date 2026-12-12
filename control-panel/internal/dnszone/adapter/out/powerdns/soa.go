package powerdns

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func (c *Client) AuthoritativeSerial(ctx context.Context) (uint32, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	name, err := dnsmessage.NewName(c.zone.Name)
	if err != nil {
		return 0, fmt.Errorf("encode authoritative zone name: %w", err)
	}
	var id [2]byte
	if _, err := rand.Read(id[:]); err != nil {
		return 0, fmt.Errorf("generate DNS query ID: %w", err)
	}
	question := dnsmessage.Question{Name: name, Type: dnsmessage.TypeSOA, Class: dnsmessage.ClassINET}
	query := dnsmessage.Message{Header: dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:])}, Questions: []dnsmessage.Question{question}}
	bytes, err := query.Pack()
	if err != nil {
		return 0, fmt.Errorf("encode SOA query: %w", err)
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", c.address)
	if err != nil {
		return 0, fmt.Errorf("dial authoritative DNS: %w", err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return 0, fmt.Errorf("set SOA query deadline: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if _, err := conn.Write(bytes); err != nil {
		return 0, fmt.Errorf("send SOA query: %w", err)
	}
	var packet [512]byte
	count, err := conn.Read(packet[:])
	if err != nil {
		return 0, fmt.Errorf("read authoritative SOA: %w", err)
	}
	var response dnsmessage.Message
	if err := response.Unpack(packet[:count]); err != nil {
		return 0, fmt.Errorf("decode SOA reply: %w", err)
	}
	if response.ID != query.ID || !response.Response || !response.Authoritative || response.Truncated || response.RCode != dnsmessage.RCodeSuccess ||
		len(response.Questions) != 1 || response.Questions[0] != question {
		return 0, fmt.Errorf("unexpected authoritative SOA reply")
	}
	for _, answer := range response.Answers {
		if soa, ok := answer.Body.(*dnsmessage.SOAResource); ok && answer.Header.Name == name && answer.Header.Class == dnsmessage.ClassINET {
			return soa.Serial, nil
		}
	}
	return 0, fmt.Errorf("authoritative DNS returned no SOA for %s", c.zone.Name)
}

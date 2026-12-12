package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeAndRender(t *testing.T) {
	zone := LocalZone()
	input := []RecordSet{
		{Owner: "App.CDN.Test", Type: "a", TTL: 120, Route: "APP.CDN.TEST."},
		{Owner: "sample", Type: "AAAA", TTL: 60, Values: []string{"2001:0db8:0::1"}},
		{Owner: "alias", Type: "CNAME", TTL: 60, Values: []string{"External.Example"}},
		{Owner: "_acme-challenge.app.cdn.test", Type: "TXT", TTL: 120, Values: []string{`a"b\c`}},
	}
	records, err := zone.Normalize(input)
	if err != nil {
		t.Fatal(err)
	}
	challenge, err := zone.Challenge("app.cdn.test", strings.Repeat("x", 43))
	if err != nil {
		t.Fatal(err)
	}
	answers, err := zone.Render(records, []Challenge{challenge}, map[string][]string{"app.cdn.test": {"192.0.2.1", "192.0.2.2"}})
	if err != nil {
		t.Fatal(err)
	}
	if records[0].Route != "app.cdn.test" || len(answers[2].Values) != 2 || answers[2].Values[0] != "192.0.2.1" || answers[3].Values[0] != "2001:db8::1" || answers[4].Values[0] != "external.example." {
		t.Fatalf("unexpected effective answers: %+v", answers)
	}
	if len(answers[5].Values) != 2 || answers[5].Values[0] != `"a\"b\\c"` || answers[5].TTL != 120 {
		t.Fatalf("unexpected TXT answer: %+v", answers[5])
	}
}

func TestRejectInvalidRecords(t *testing.T) {
	zone := LocalZone()
	for _, records := range [][]RecordSet{
		{{Owner: "other.example", Type: "A", TTL: 60, Values: []string{"127.0.0.1"}}},
		{{Owner: "@", Type: "CNAME", TTL: 60, Values: []string{"other.example"}}},
		{{Owner: "app", Type: "A", TTL: 60, Route: "different.cdn.test"}},
		{{Owner: "app", Type: "A", TTL: 60, Values: []string{"2001:db8::1"}}},
		{{Owner: "app", Type: "AAAA", TTL: 60, Values: []string{"::ffff:192.0.2.1"}}},
		{{Owner: "app", Type: "TXT", TTL: 1, Values: []string{"short ttl"}}},
		{{Owner: "app", Type: "CNAME", TTL: 60, Values: []string{"a.example"}}, {Owner: "app.cdn.test.", Type: "TXT", TTL: 60, Values: []string{"value"}}},
		{{Owner: "app", Type: "A", TTL: 60, Values: []string{"192.0.2.1"}}, {Owner: "APP.CDN.TEST", Type: "A", TTL: 120, Values: []string{"192.0.2.2"}}},
	} {
		if _, err := zone.Normalize(records); !errors.Is(err, ErrInvalid) {
			t.Errorf("unexpected validation result for %+v: %v", records, err)
		}
	}
}

package powerdns

import "testing"

func TestPowerDNSTXTAPIEscapes(t *testing.T) {
	for _, tt := range []struct{ canonical, api string }{
		{`"a simple value"`, `"a simple value"`},
		{`"a \"quoted\" value"`, `"a \\\"quoted\\\" value"`},
		{`"back\\slash"`, `"back\\\\slash"`},
		{`"\195\169"`, `"\195\169"`},
	} {
		if got := txtForAPI(tt.canonical); got != tt.api {
			t.Errorf("format %q: got %q want %q", tt.canonical, got, tt.api)
		}
	}
}

package audit

import (
	"net/http/httptest"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

// request_ip was "unknown" on every record, because the headers were looked up
// under names PocketBase had already rewritten. It must be the connection's
// address, and a header counts only once the app trusts it.
func TestRequestIP(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	for name, tt := range map[string]struct {
		trusted []string
		headers map[string]string
		want    string
	}{
		"direct":                  {nil, nil, "192.0.2.10"},
		"forged, nothing trusted": {nil, map[string]string{"X-Forwarded-For": "1.2.3.4", "CF-Connecting-IP": "1.2.3.4", "X-Real-IP": "1.2.3.4"}, "192.0.2.10"},
		"trusted proxy":           {[]string{"X-Forwarded-For"}, map[string]string{"X-Forwarded-For": "198.51.100.7"}, "198.51.100.7"},
		// The proxy appends the address it saw, so what the client sent is on the left.
		"forged through a trusted proxy": {[]string{"X-Forwarded-For"}, map[string]string{"X-Forwarded-For": "1.2.3.4, 198.51.100.7", "CF-Connecting-IP": "1.2.3.4"}, "198.51.100.7"},
	} {
		t.Run(name, func(t *testing.T) {
			app.Settings().TrustedProxy.Headers = tt.trusted

			req := httptest.NewRequest("PATCH", "/api/collections/things/records/x", nil)
			req.RemoteAddr = "192.0.2.10:51000"
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			e := &core.RecordRequestEvent{RequestEvent: &core.RequestEvent{App: app}}
			e.Request = req

			if got := extractRequestInfo(e)[AuditLogFields.RequestIP]; got != tt.want {
				t.Errorf("request_ip = %v, want %s", got, tt.want)
			}
		})
	}
}

package audit

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

// PocketBase runs the request hooks inside a transaction for a batch request
// and for the first OAuth2 sign-in of a new user. Saving the audit record
// through the main app there waited for a lock the transaction held: the batch
// failed at its timeout, and the sign-in blocked every write until a restart.
// A batch is the one of the two that needs no OAuth2 provider.
func TestRequestEventsInsideTransaction(t *testing.T) {
	for name, tt := range map[string]struct {
		lastTitle  string // the update that ends the batch
		wantStatus int
		want       []string
	}{
		"committed": {"new", http.StatusOK, []string{
			EventTypeCreate, EventTypeCreateRequest, EventTypeDelete, EventTypeDeleteRequest, EventTypeUpdate, EventTypeUpdateRequest,
		}},
		// The audit records are part of the transaction, so they go with it.
		"rolled back": {"much too long", http.StatusBadRequest, nil},
	} {
		t.Run(name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Cleanup)

			things := core.NewBaseCollection("things")
			things.Fields.Add(&core.TextField{Name: "title", Max: 5})
			things.CreateRule, things.UpdateRule, things.DeleteRule = types.Pointer(""), types.Pointer(""), types.Pointer("")
			if err := app.Save(things); err != nil {
				t.Fatal(err)
			}
			var ids []string
			for range 2 {
				r := core.NewRecord(things)
				r.Set("title", "old")
				if err := app.Save(r); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, r.Id)
			}

			options := Options{CollectionName: "audit_logs", LogRequestEvents: true, LogSuccessEvents: true}
			if err := ensureAuditCollection(app, options.CollectionName); err != nil {
				t.Fatal(err)
			}
			if err := registerHooks(app, options); err != nil {
				t.Fatal(err)
			}

			app.Settings().Batch.Enabled = true
			app.Settings().Batch.MaxRequests = 10
			router, err := apis.NewRouter(app)
			if err != nil {
				t.Fatal(err)
			}
			mux, err := router.BuildMux()
			if err != nil {
				t.Fatal(err)
			}

			body := `{"requests":[
				{"method":"POST","url":"/api/collections/things/records","body":{"title":"made"}},
				{"method":"DELETE","url":"/api/collections/things/records/` + ids[0] + `"},
				{"method":"PATCH","url":"/api/collections/things/records/` + ids[1] + `","body":{"title":"` + tt.lastTitle + `"}}
			]}`
			req := httptest.NewRequest(http.MethodPost, "/api/batch", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, req)

			if res.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", res.Code, tt.wantStatus, res.Body)
			}
			records, err := app.FindAllRecords(options.CollectionName)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range records {
				got = append(got, r.GetString(AuditLogFields.EventType))
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("audit events = %v, want %v", got, tt.want)
			}
		})
	}
}

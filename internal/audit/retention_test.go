package audit

import (
	"errors"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const retentionTestCollection = "audit_logs_test"

// newRetentionApp returns a test app with an audit collection that holds n
// records, each a day older than the one before, starting a day ago.
func newRetentionApp(t *testing.T, n int) *tests.TestApp {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	collection := core.NewBaseCollection(retentionTestCollection)
	collection.Fields.Add(&core.DateField{Name: AuditLogFields.Timestamp})
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < n; i++ {
		record := core.NewRecord(collection)
		ts, _ := types.ParseDateTime(time.Now().Add(-time.Duration(i+1) * 24 * time.Hour))
		record.Set(AuditLogFields.Timestamp, ts)
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func retentionOptions(maxAge time.Duration, maxRecords int) Options {
	return Options{
		CollectionName: retentionTestCollection,
		Retention:      &RetentionPolicy{MaxAge: maxAge, MaxRecords: maxRecords},
	}
}

// refuseDeletes makes every delete in the audit collection fail.
func refuseDeletes(app core.App) {
	app.OnRecordDelete(retentionTestCollection).BindFunc(func(e *core.RecordEvent) error {
		return errors.New("refused by test")
	})
}

// runWithin fails the test if f does not return within d. It is how the
// tests catch the loop that used to never end.
func runWithin(t *testing.T, d time.Duration, f func() int) int {
	t.Helper()
	done := make(chan int, 1)
	go func() { done <- f() }()
	select {
	case n := <-done:
		return n
	case <-time.After(d):
		t.Fatal("retention did not return: a batch with no successful delete must stop the loop")
		return 0
	}
}

func countRecords(t *testing.T, app core.App) int {
	t.Helper()
	n, err := app.CountRecords(retentionTestCollection)
	if err != nil {
		t.Fatal(err)
	}
	return int(n)
}

func TestDeleteByAgeDeletesOnlyOldRecords(t *testing.T) {
	app := newRetentionApp(t, 5)

	// Records are 1 to 5 days old; a 3.5-day limit removes the two oldest.
	deleted := deleteByAge(app, retentionOptions(84*time.Hour, 0))

	if deleted != 2 {
		t.Fatalf("deleted %d records, want 2", deleted)
	}
	if got := countRecords(t, app); got != 3 {
		t.Fatalf("%d records left, want 3", got)
	}
}

func TestDeleteByAgeStopsWhenNoDeleteSucceeds(t *testing.T) {
	app := newRetentionApp(t, 3)
	refuseDeletes(app)

	deleted := runWithin(t, 10*time.Second, func() int {
		return deleteByAge(app, retentionOptions(time.Hour, 0))
	})

	if deleted != 0 {
		t.Fatalf("deleted %d records, want 0", deleted)
	}
	if got := countRecords(t, app); got != 3 {
		t.Fatalf("%d records left, want 3", got)
	}
}

func TestDeleteByCountKeepsTheNewest(t *testing.T) {
	app := newRetentionApp(t, 5)

	deleted := deleteByCount(app, retentionOptions(0, 2))

	if deleted != 3 {
		t.Fatalf("deleted %d records, want 3", deleted)
	}
	if got := countRecords(t, app); got != 2 {
		t.Fatalf("%d records left, want 2", got)
	}
}

func TestDeleteByCountStopsWhenNoDeleteSucceeds(t *testing.T) {
	app := newRetentionApp(t, 3)
	refuseDeletes(app)

	deleted := runWithin(t, 10*time.Second, func() int {
		return deleteByCount(app, retentionOptions(0, 1))
	})

	if deleted != 0 {
		t.Fatalf("deleted %d records, want 0", deleted)
	}
}

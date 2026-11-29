package audit

import (
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	// retentionJobID is the cron job identifier for the retention cleanup task.
	retentionJobID = "pb_audit_retention"

	// retentionBatchSize is the number of records to delete per batch
	// to avoid loading too many records into memory at once.
	retentionBatchSize = 100
)

// registerRetention registers a cron job that periodically cleans up old audit logs.
//
// The cron job runs on the schedule defined by options.Retention.Interval and enforces
// both MaxAge and MaxRecords constraints (whichever are set).
func registerRetention(app *pocketbase.PocketBase, options Options) error {
	retention := options.Retention

	// Nothing to do if neither constraint is set
	if retention.MaxAge <= 0 && retention.MaxRecords <= 0 {
		return nil
	}

	app.Cron().MustAdd(retentionJobID, retention.Interval, func() {
		runRetention(app, options)
	})

	if options.LogToConsole {
		fmt.Printf("✅ SUCCESS Retention policy cron job registered (schedule: %s)\n", retention.Interval)
	}

	return nil
}

// runRetention executes the retention cleanup logic.
//
// It enforces two independent constraints:
// 1. MaxAge: deletes records with timestamp older than Now() - MaxAge
// 2. MaxRecords: if total count exceeds MaxRecords, deletes the oldest excess records
//
// Errors are logged but never propagated — retention failures must not affect the application.
func runRetention(app core.App, options Options) {
	retention := options.Retention

	if options.LogToConsole {
		fmt.Println("🧹 AUDIT  Running retention cleanup...")
	}

	// Age-based cleanup
	if retention.MaxAge > 0 {
		deleted := deleteByAge(app, options)
		if options.LogToConsole && deleted > 0 {
			fmt.Printf("🧹 AUDIT  Deleted %d records exceeding max age (%v)\n", deleted, retention.MaxAge)
		}
	}

	// Count-based cleanup
	if retention.MaxRecords > 0 {
		deleted := deleteByCount(app, options)
		if options.LogToConsole && deleted > 0 {
			fmt.Printf("🧹 AUDIT  Deleted %d records exceeding max count (%d)\n", deleted, retention.MaxRecords)
		}
	}

	if options.LogToConsole {
		fmt.Println("🧹 AUDIT  Retention cleanup complete")
	}
}

// deleteByAge deletes audit records older than MaxAge in batches.
// Returns the total number of records deleted.
func deleteByAge(app core.App, options Options) int {
	cutoff := time.Now().Add(-options.Retention.MaxAge).UTC().Format("2006-01-02 15:04:05.000Z")
	filter := fmt.Sprintf("%s < '%s'", AuditLogFields.Timestamp, cutoff)

	totalDeleted := 0
	for {
		records, err := app.FindRecordsByFilter(
			options.CollectionName,
			filter,
			AuditLogFields.Timestamp,
			retentionBatchSize,
			0,
		)
		if err != nil {
			if options.LogToConsole {
				fmt.Printf("⚠️  WARNING Retention age query failed: %v\n", err)
			}
			break
		}

		if len(records) == 0 {
			break
		}

		deleted := deleteBatch(app, options, records)
		totalDeleted += deleted

		// Each pass reads again from offset 0, so a batch in which every
		// delete failed would come back unchanged on the next pass. Stop
		// instead of looping forever; the next scheduled run tries again.
		if deleted == 0 {
			app.Logger().Warn("pb-audit: retention stopped, no record in the batch could be deleted",
				"collection", options.CollectionName, "batch", len(records))
			break
		}
	}

	return totalDeleted
}

// deleteBatch deletes each record and returns how many deletes succeeded.
// A failed delete is always logged, whatever LogToConsole says.
func deleteBatch(app core.App, options Options, records []*core.Record) int {
	deleted := 0
	for _, record := range records {
		if err := app.Delete(record); err != nil {
			app.Logger().Warn("pb-audit: retention failed to delete a record",
				"collection", options.CollectionName, "id", record.Id, "error", err)
			continue
		}
		deleted++
	}
	return deleted
}

// deleteByCount deletes the oldest audit records that exceed MaxRecords.
// Returns the total number of records deleted.
func deleteByCount(app core.App, options Options) int {
	total, err := app.CountRecords(options.CollectionName)
	if err != nil {
		if options.LogToConsole {
			fmt.Printf("⚠️  WARNING Retention count query failed: %v\n", err)
		}
		return 0
	}

	excess := int(total) - options.Retention.MaxRecords
	if excess <= 0 {
		return 0
	}

	totalDeleted := 0
	remaining := excess

	for remaining > 0 {
		batchSize := retentionBatchSize
		if remaining < batchSize {
			batchSize = remaining
		}

		records, err := app.FindRecordsByFilter(
			options.CollectionName,
			"",
			AuditLogFields.Timestamp,
			batchSize,
			0,
		)
		if err != nil {
			if options.LogToConsole {
				fmt.Printf("⚠️  WARNING Retention count-based query failed: %v\n", err)
			}
			break
		}

		if len(records) == 0 {
			break
		}

		deleted := deleteBatch(app, options, records)
		totalDeleted += deleted

		// The same reason as in deleteByAge: a batch with no successful
		// delete would be read again unchanged.
		if deleted == 0 {
			app.Logger().Warn("pb-audit: retention stopped, no record in the batch could be deleted",
				"collection", options.CollectionName, "batch", len(records))
			break
		}

		remaining -= deleted
	}

	return totalDeleted
}

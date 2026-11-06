// Package pbaudit provides comprehensive audit logging for PocketBase applications.
//
// This library tracks all record operations (create, update, delete), API requests,
// and authentication events, creating a complete audit trail with before/after states,
// user attribution, and request metadata.
//
// DUAL-TRACKING SYSTEM:
// pb-audit uses a dual-tracking approach for complete audit trails:
//
// 1. REQUEST EVENTS (before commit):
//   - Capture user intent and request context (IP, user, method, URL)
//   - Include before state for updates/deletes
//   - Fire before database commit (may not complete if validation fails)
//
// 2. SUCCESS EVENTS (after commit):
//   - Confirm operation committed to database
//   - Include final state after all hooks/validations
//   - Guarantee operation succeeded
//
// This provides visibility into both what was attempted and what actually happened.
//
// Example usage:
//
//	app := pocketbase.New()
//	if err := pbaudit.Setup(app, pbaudit.DefaultOptions()); err != nil {
//	    log.Fatalf("Failed to setup audit logging: %v", err)
//	}
//	app.Start()
package pbaudit

import (
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/skeeeon/pb-audit/internal/audit"
)

// RetentionPolicy configures automatic cleanup of old audit logs.
//
// Both MaxAge and MaxRecords can be used independently or together.
// When both are set, both constraints are enforced (records must satisfy both).
// If neither is set, no cleanup is performed.
//
// Example:
//
//	options.Retention = &pbaudit.RetentionPolicy{
//	    MaxAge:     90 * 24 * time.Hour, // Delete logs older than 90 days
//	    MaxRecords: 100000,              // Keep at most 100k records
//	    Interval:   "0 2 * * *",         // Run cleanup at 2 AM daily
//	}
type RetentionPolicy struct {
	MaxAge     time.Duration // Delete records older than this duration (0 = disabled)
	MaxRecords int           // Keep at most this many records, oldest deleted first (0 = disabled)
	Interval   string        // Cron expression for cleanup schedule (default: "0 0 * * *" = daily midnight)
}

// Options configures the behavior of audit logging.
type Options struct {
	// Collection configuration
	CollectionName string // Name for audit logs collection (default: "audit_logs")

	// What to log
	LogRequestEvents bool // Log API request events (default: true)
	LogSuccessEvents bool // Log database success events (default: true)
	LogAuthEvents    bool // Log authentication events (default: true)

	// Optional filtering
	// EventFilter allows custom filtering logic for events
	// Return true to log the event, false to skip it
	// Parameters: collectionName, eventType
	//
	// Example:
	//   EventFilter: func(collectionName, eventType string) bool {
	//       // Only log events for sensitive collections
	//       return collectionName == "users" || collectionName == "payments"
	//   }
	EventFilter func(collectionName, eventType string) bool

	// SnapshotCollections names the collections whose before/after VALUES are
	// written to before_changes and after_changes. Every audited collection
	// always records changed_fields -- the NAMES of the fields that moved --
	// whether or not it is listed here.
	//
	// The default, nil, stores no values anywhere. That is deliberate. A
	// snapshot copies every field a record has except the ones the collection
	// marks hidden, and "not hidden" is not the same question as "safe to keep
	// a permanent second copy of": an application routinely has to leave a
	// credential readable so that the identity owning it can fetch it back,
	// while relying on row-level API rules to decide who sees which row. The
	// audit collection has no row scoping, so a value that was protected by
	// scoping is not protected here. Names alone keep the trail useful and the
	// copy out of it.
	//
	// List the collections whose diffs a human actually reads -- inventory,
	// memberships, settings -- and leave out anything holding a secret:
	//
	//   options.SnapshotCollections = []string{"products", "memberships"}
	//
	// It is an allowlist rather than a set of fields to redact because a deny
	// list stops covering a sensitive field the moment someone adds one, and
	// does so silently.
	SnapshotCollections []string

	// Retention policy for automatic cleanup (nil = no cleanup)
	Retention *RetentionPolicy

	// Logging
	LogToConsole bool // Enable console logging (default: true)
}

// DefaultOptions returns sensible defaults for audit logging.
//
// Default configuration:
//   - CollectionName: "audit_logs"
//   - LogRequestEvents: true (track API operations)
//   - LogSuccessEvents: true (track database operations)
//   - LogAuthEvents: true (track authentication)
//   - EventFilter: nil (log all events)
//   - SnapshotCollections: nil (record changed field names, no values)
//   - LogToConsole: true (enable logging)
func DefaultOptions() Options {
	return Options{
		CollectionName:   "audit_logs",
		LogRequestEvents: true,
		LogSuccessEvents: true,
		LogAuthEvents:    true,
		EventFilter:      nil,
		LogToConsole:     true,
	}
}

// Setup initializes audit logging for a PocketBase application.
//
// This is the main entry point that creates the audit collection and registers hooks.
//
// BEHAVIOR:
// - Non-destructive: Only creates collection if it doesn't exist
// - Preserves customizations: Won't overwrite API rules after initial setup
// - Always registers hooks: Even if collection already exists
//
// PARAMETERS:
//   - app: PocketBase application instance
//   - options: Configuration options (use DefaultOptions() for defaults)
//
// RETURNS:
//   - nil on successful setup
//   - error if setup fails
//
// Example:
//
//	app := pocketbase.New()
//
//	// With default options
//	if err := pbaudit.Setup(app, pbaudit.DefaultOptions()); err != nil {
//	    log.Fatal(err)
//	}
//
//	// With custom options
//	options := pbaudit.DefaultOptions()
//	options.CollectionName = "my_audit_logs"
//	options.LogAuthEvents = false
//	if err := pbaudit.Setup(app, options); err != nil {
//	    log.Fatal(err)
//	}
func Setup(app *pocketbase.PocketBase, options Options) error {
	// Apply defaults for any zero-value fields
	options = applyDefaults(options)

	// Validate options
	if err := validateOptions(options); err != nil {
		return fmt.Errorf("invalid options: %w", err)
	}

	// Convert public Options to internal Options
	internalOpts := audit.Options{
		CollectionName:      options.CollectionName,
		LogRequestEvents:    options.LogRequestEvents,
		LogSuccessEvents:    options.LogSuccessEvents,
		LogAuthEvents:       options.LogAuthEvents,
		EventFilter:         options.EventFilter,
		SnapshotCollections: options.SnapshotCollections,
		LogToConsole:        options.LogToConsole,
	}

	// Convert retention policy if set
	if options.Retention != nil {
		interval := options.Retention.Interval
		if interval == "" {
			interval = "0 0 * * *"
		}
		internalOpts.Retention = &audit.RetentionPolicy{
			MaxAge:     options.Retention.MaxAge,
			MaxRecords: options.Retention.MaxRecords,
			Interval:   interval,
		}
	}

	// Initialize after app bootstrap
	app.OnBootstrap().BindFunc(func(e *core.BootstrapEvent) error {
		// Wait for bootstrap to complete
		if err := e.Next(); err != nil {
			return err
		}

		return audit.Initialize(app, internalOpts)
	})

	return nil
}

// applyDefaults fills in default values for missing options.
func applyDefaults(options Options) Options {
	defaults := DefaultOptions()

	if options.CollectionName == "" {
		options.CollectionName = defaults.CollectionName
	}

	// For boolean fields, we can't distinguish between false and unset,
	// so we check if ALL logging options are false, which is unlikely to be intentional
	if !options.LogRequestEvents && !options.LogSuccessEvents && !options.LogAuthEvents {
		options.LogRequestEvents = defaults.LogRequestEvents
		options.LogSuccessEvents = defaults.LogSuccessEvents
		options.LogAuthEvents = defaults.LogAuthEvents
	}

	return options
}

// validateOptions validates the provided options.
func validateOptions(options Options) error {
	if options.CollectionName == "" {
		return fmt.Errorf("collection name cannot be empty")
	}

	// At least one logging option should be enabled
	if !options.LogRequestEvents && !options.LogSuccessEvents && !options.LogAuthEvents {
		return fmt.Errorf("at least one logging option must be enabled")
	}

	return nil
}

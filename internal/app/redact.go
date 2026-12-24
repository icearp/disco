package app

import (
	"context"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
)

// Redacted counts what Redact read and changed.
type Redacted = store.Redacted

// ErrUnfinished is the error of a Redact that replaced the secrets that are stored, and
// then did not get to its end, so that the database file can still hold copies of them.
var ErrUnfinished = store.ErrUnfinished

// RunningError is the error of a Redact while a scan runs.
type RunningError = store.RunningError

// Redact redacts every stored version and every diff again with the rules, and logs no
// change. It gives a *RunningError while a scan runs.
func (d *Database) Redact(ctx context.Context, rules *Rules) (Redacted, error) {
	return d.store.Redact(ctx, time.Now(), redacting(rules)) //nolint:wrapcheck // it says what was done
}

// NeedsRedaction says whether Redact has something to look at that was stored with other
// rules, or before its plugin declared one of its secret paths.
func (d *Database) NeedsRedaction(ctx context.Context, rules *Rules) (bool, error) {
	return d.store.NeedsRedaction(ctx, rules.RulesSHA256()) //nolint:wrapcheck // it says what was read
}

func redacting(rules *Rules) store.Redacting {
	return store.Redacting{
		RulesSHA256: rules.RulesSHA256(),
		Version: func(version change.Version, schema change.Schema) (change.Version, error) {
			redacted, err := engine.Redacted(version, schema, rules)
			if err != nil {
				return change.Version{}, fmt.Errorf("a version of %s: %w", version.ResourceId, err)
			}
			return redacted, nil
		},
		Diff: func(entries []canon.Entry, schema change.Schema) ([]canon.Entry, error) {
			paths := redact.Paths{Secret: schema.Secret, Volatile: schema.Volatile, Ordered: schema.Ordered}
			redacted := make([]canon.Entry, 0, len(entries))
			for _, entry := range entries {
				at, err := canon.ParsePath(entry.Path)
				if err != nil {
					return nil, fmt.Errorf("a diff entry: %w", err)
				}
				if entry.Before, err = rules.Side(entry.Before, at, paths); err != nil {
					return nil, fmt.Errorf("the diff entry at %s: %w", entry.Path, err)
				}
				if entry.After, err = rules.Side(entry.After, at, paths); err != nil {
					return nil, fmt.Errorf("the diff entry at %s: %w", entry.Path, err)
				}
				redacted = append(redacted, entry)
			}
			return redacted, nil
		},
	}
}

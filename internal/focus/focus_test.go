package focus_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/icearp/disco/internal/focus"
	"github.com/icearp/disco/internal/store/sqlite"
)

// TestSynonym covers the seven names that the design's section "FOCUS mapping" rejects
// as column names, and the FOCUS column IDs that stand in their place.
func TestSynonym(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"AccountId":      focus.SubAccountId,
		"ProviderName":   focus.ServiceProviderName,
		"SubscriptionId": focus.SubAccountId,
		"ProjectId":      focus.SubAccountId,
		"Location":       focus.RegionId,
		"Zone":           focus.AvailabilityZone,
		"Labels":         focus.Tags,
		"accountid":      focus.SubAccountId,
		"LABELS":         focus.Tags,
	} {
		if got, isSynonym := focus.Synonym(name); !isSynonym || got != want {
			t.Errorf("Synonym(%s) = %q, %t, want %q, true", name, got, isSynonym, want)
		}
		if _, isSynonym := focus.Synonym(want); isSynonym {
			t.Errorf("Synonym(%s) says that the FOCUS column ID is a synonym", want)
		}
	}
	for _, name := range []string{"ResourceId", "RegionName", "BillingAccountId", "OwnerAccountId", "ZoneId", ""} {
		if got, isSynonym := focus.Synonym(name); isSynonym || got != "" {
			t.Errorf("Synonym(%s) = %q, %t, want no synonym", name, got, isSynonym)
		}
	}
}

// TestNoColumnIsASynonym is the test of the design's section "FOCUS mapping": no
// column of a table or of a view of a new database has a usual synonym of a FOCUS term
// as its name.
func TestNoColumnIsASynonym(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	if err = database.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	// The store's package registers the driver.
	file, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	defer file.Close() //nolint:errcheck // the test only reads
	const columns = `SELECT m.name, c.name FROM sqlite_schema m JOIN pragma_table_xinfo(m.name) c
	  WHERE m.type IN ('table', 'view') ORDER BY m.name, c.cid`
	rows, err := file.QueryContext(t.Context(), columns)
	if err != nil {
		t.Fatalf("read the columns of the schema: %v", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read
	read := map[string]bool{}
	for rows.Next() {
		var owner, name string
		if err := rows.Scan(&owner, &name); err != nil {
			t.Fatalf("read a column of the schema: %v", err)
		}
		read[owner+"."+name] = true
		if columnId, isSynonym := focus.Synonym(name); isSynonym {
			t.Errorf("the column %s of %s has a synonym of a FOCUS term as its name: FOCUS calls it %s", name, owner, columnId)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the columns of the schema: %v", err)
	}
	if !read["Resource.SubAccountId"] || !read["CurrentResource.SubAccountId"] {
		t.Errorf("the columns read do not hold those of a table and of a view: %v", read)
	}
}

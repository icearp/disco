package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// unusedTests are the tests of [store.Store.DropUnreferenced]. They cover "The core applies
// the in-use rule" under "Provider plugin code structure" in the design: "at the end of
// the scan the core drops each marked record that no stored reference points to".
func unusedTests() map[string]func(*testing.T, *played) {
	return map[string]func(*testing.T, *played){
		"AMarkedResourceThatIsNotInUse":   markedAndNotInUse,
		"AMarkedResourceThatIsInUse":      markedAndInUse,
		"AReferenceThatGoes":              referenceThatGoes,
		"AReferenceThatWentEarlier":       referenceThatWentEarlier,
		"AMarkedResourceUsedByAnother":    markedAndUsedByAnother,
		"AMarkedResourceOfAnotherAccount": markedInAnotherSubAccount,
		"AMarkedResourceThatWasReplaced":  markedAndReplaced,
		"AMarkedResourceThatIsNamed":      markedAndNamed,
		"AMarkedTargetByUniqueId":         markedTargetByUniqueId,
		"DroppingWithoutALock":            dropWithoutALock,
		"DroppingBesideAnotherScan":       dropBesideAnotherScan,
		"ANameAtAnotherProvider":          namedAtAnotherProvider,
		"AMarkedResourceUsedByItsOwnType": markedAndUsedByItsOwnType,
		"AResourceThatLosesItsMark":       markThatGoes,
		"AMarkedParent":                   markedParent,
		"MarkedResourcesInARing":          markedInARing,
		"AMarkedResourceWithNoUniqueId":   markedWithoutUniqueId,
		"AnItemThatAccountsShare":         sharedByAccounts,
		"AnItemThatTheProviderShares":     sharedByTheProvider,
		"AnItemThatItsOwnerHasNot":        sharedByAnOwnerThatHasItNot,
	}
}

// marked marks a record as one to keep only while it is referred to.
func marked(record *store.Record) { record.KeepIfReferenced = true }

// ofOther gives a record another type than the suite's one.
func ofOther(record *store.Record) { record.ResourceType = "T::Other" }

// to gives a record a reference.
func to(target string) func(*store.Record) {
	return func(record *store.Record) {
		record.Relationships = []change.Edge{{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: target}}
	}
}

// drop ends a scan's units, and returns when.
func (p *played) drop(scanId int64) time.Time {
	p.t.Helper()

	now := p.clock.next()
	if err := p.store.DropUnreferenced(p.t.Context(), scanId, now.In(elsewhere())); err != nil {
		p.t.Fatalf("DropUnreferenced gave the error %v", err)
	}
	return now
}

// wantStored says whether resources exist in the store.
func (p *played) wantStored(want bool, ids ...string) {
	p.t.Helper()

	for _, resourceId := range ids {
		if _, found := p.current(provider, resourceId); found != want {
			p.t.Errorf("the store has %s: %t, want %t", resourceId, found, want)
		}
	}
	if err := p.store.Check(p.t.Context()); err != nil {
		p.t.Errorf("Check gave the error %v", err)
	}
}

// markedAndNotInUse covers a marked item that nothing refers to, in two scans: it is not
// stored, no scan logs it, and an item with no mark stays.
func markedAndNotInUse(t *testing.T, p *played) {
	t.Helper()

	for range 2 {
		scanId := p.scan()
		plain := p.thing("thing/plain", `{}`)
		unused := p.thing("thing/unused", `{}`, marked, to("thing/plain"))
		first := &run{records: []store.Record{plain, unused}}
		p.complete(scanId, first)
		p.drop(scanId)
		p.wantStored(true, "thing/plain")
		p.wantStored(false, "thing/unused")
		for _, logged := range p.periods(scanId) {
			if logged.resourceId != "thing/plain" {
				t.Errorf("scan %d logged %v", scanId, logged)
			}
		}
		// The unit's row says what the provider sent.
		if runs, err := p.store.UnitRuns(t.Context(), scanId); err != nil || len(runs) != 1 || runs[0].RecordCount != 2 {
			t.Errorf("UnitRuns gave %+v and the error %v, want one row with 2 records", runs, err)
		}
	}
}

// markedAndInUse covers a marked item that an unmarked one of another type refers to.
func markedAndInUse(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.complete(scanId, &run{records: []store.Record{p.thing("thing/used", `{}`, marked)}})
	p.complete(scanId, &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{}`, ofOther, to("thing/used"))}})
	p.drop(scanId)
	p.wantStored(true, "thing/used", "other/user")
	if logged := p.periods(scanId); len(logged) != 2 {
		t.Errorf("the scan logged %v, want two changes", logged)
	}
}

// markedTargetByUniqueId covers an edge that names a marked item by its unique ID, where no
// property has that ID as its whole text. It counts in the item's Region alone.
func markedTargetByUniqueId(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.complete(scanId, &run{region: "west", records: []store.Record{
		p.thing("thing/used", `{}`, marked, withUniqueId("u-1")), p.thing("thing/far", `{}`, marked, withUniqueId("u-2")),
	}})
	p.complete(scanId, &run{region: "west", collector: "t.other", records: []store.Record{p.thing("other/user", `{}`, ofOther, to("u-1"))}})
	p.complete(scanId, &run{region: "east", collector: "t.other", records: []store.Record{p.thing("other/east", `{}`, ofOther, to("u-2"))}})
	p.drop(scanId)
	p.wantStored(true, "thing/used")
	p.wantStored(false, "thing/far")
}

// markedAndNamed covers "a record of another type holds its ResourceId or unique ID as a
// whole value", under "Scan and change semantics" in the design, and what happens when the
// name goes. A longer text that holds the ID, and a name in another Region or in an item of
// the same type, keep nothing.
func markedAndNamed(t *testing.T, p *played) {
	t.Helper()

	named := func(id string) store.Record { return p.thing("thing/"+id, `{"Id":"`+id+`"}`, marked, withUniqueId(id)) }
	things := []store.Record{named("u-1"), named("u-2"), named("u-3"), p.thing("thing/peer", `{"Peer":"u-3"}`)}
	first := p.scan()
	p.complete(first, &run{region: "west", records: things})
	p.complete(first, &run{region: "west", collector: "t.other", records: []store.Record{
		p.thing("other/user", `{"Routes":[{"Target":"u-1"},{"Target":"over u-2"}]}`, ofOther),
	}})
	p.complete(first, &run{region: "east", collector: "t.other", records: []store.Record{p.thing("other/far", `{"Target":"u-2","Own":"u-4"}`, ofOther)}})
	p.complete(first, &run{region: "east", records: []store.Record{named("u-4")}})
	p.drop(first)
	p.wantStored(true, "thing/u-1", "thing/u-4")
	p.wantStored(false, "thing/u-2", "thing/u-3")

	second := p.scan()
	p.complete(second, &run{region: "west", records: things})
	p.complete(second, &run{region: "west", collector: "t.other", records: []store.Record{p.thing("other/user", `{"Routes":[]}`, ofOther)}})
	ended := p.drop(second)
	p.wantStored(false, "thing/u-1")
	logged := p.periods(second)
	if want := (period{change.Deleted, "thing/u-1", "", logged[0].start, ended}); len(logged) != 2 || logged[1] != want {
		t.Errorf("the scan logged %v, want %v last", logged, want)
	}
}

// referenceThatGoes covers a marked item whose last reference goes: it is deleted, in
// a change period that starts when the reference was last seen.
func referenceThatGoes(t *testing.T, p *played) {
	t.Helper()

	first := p.scan()
	used := p.thing("thing/used", `{}`, marked)
	p.complete(first, &run{records: []store.Record{used}})
	user := &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{"Size":1}`, ofOther, to("thing/used"))}}
	p.complete(first, user)
	p.drop(first)

	second := p.scan()
	p.complete(second, &run{records: []store.Record{used}})
	changed := &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{"Size":2}`, ofOther)}}
	p.complete(second, changed)
	p.drop(second)
	p.wantStored(false, "thing/used")
	logged := p.periods(second)
	if len(logged) != 2 {
		t.Fatalf("the scan logged %v, want two changes", logged)
	}
	want := period{change.Deleted, "thing/used", "", logged[0].start, logged[1].end}
	if logged[1] != want || logged[0].start.IsZero() || !logged[1].end.After(changed.ended) {
		t.Errorf("the scan logged %v, want %v with an end after %v", logged[1], want, changed.ended)
	}
	if p.drop(second); len(p.periods(second)) != 2 {
		t.Error("a second drop logged a change")
	}
}

// referenceThatWentEarlier covers a reference that went in a scan which was cut short,
// so that it dropped nothing: the next scan does, in a period from the start of the scan
// that first saw the item.
func referenceThatWentEarlier(t *testing.T, p *played) {
	t.Helper()

	first, started := p.scanAt()
	used := p.thing("thing/used", `{}`, marked)
	p.complete(first, &run{records: []store.Record{used}})
	p.complete(first, &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{"Size":1}`, ofOther, to("thing/used"))}})
	p.complete(p.scan(), &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{"Size":2}`, ofOther)}})

	third := p.scan()
	p.complete(third, &run{records: []store.Record{used}})
	ended := p.drop(third)
	p.wantStored(false, "thing/used")
	p.wantPeriods(third, period{change.Deleted, "thing/used", "", started, ended})
}

// markedAndUsedByAnother covers a marked item that only another marked item refers to:
// it goes with that one, and stays with it.
func markedAndUsedByAnother(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	chain := func(end string) []store.Record {
		return []store.Record{p.thing("other/"+end, `{}`, ofOther, marked, to("thing/"+end))}
	}
	p.complete(scanId, &run{records: []store.Record{p.thing("thing/unused", `{}`, marked), p.thing("thing/used", `{}`, marked)}})
	user := p.thing("third/user", `{}`, to("other/used"), func(record *store.Record) { record.ResourceType = "T::Third" })
	p.complete(scanId, &run{collector: "t.other", records: append(append(chain("unused"), chain("used")...), user)})
	p.drop(scanId)
	p.wantStored(false, "thing/unused", "other/unused")
	p.wantStored(true, "thing/used", "other/used", "third/user")
}

// markedAndUsedByItsOwnType covers "a record of another type refers to it": a reference
// from an item of the same type keeps nothing.
func markedAndUsedByItsOwnType(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.complete(scanId, &run{records: []store.Record{
		p.thing("thing/a", `{}`, marked, to("thing/b")), p.thing("thing/b", `{}`, marked, to("thing/a")),
	}})
	p.drop(scanId)
	p.wantStored(false, "thing/a", "thing/b")
}

// markedInAnotherSubAccount covers a marked item of a Sub Account that the scan does not
// write: it stays.
func markedInAnotherSubAccount(t *testing.T, p *played) {
	t.Helper()

	elsewhere := p.thing("thing/elsewhere", `{}`, marked, ofGuest)
	p.complete(p.scan(), &run{subAccount: guest, records: []store.Record{elsewhere}})
	scanId := p.scan()
	p.complete(scanId, &run{records: []store.Record{p.thing("thing/here", `{}`, marked)}})
	p.drop(scanId)
	p.wantStored(true, "thing/elsewhere")
	p.wantStored(false, "thing/here")
}

// markedAndReplaced covers a marked item that is replaced in the scan in which it is no
// longer in use: the log says that the old one was replaced and that the new one went.
func markedAndReplaced(t *testing.T, p *played) {
	t.Helper()

	first := p.scan()
	user := func(edit ...func(*store.Record)) *run {
		return &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{}`, append(edit, ofOther)...)}}
	}
	p.complete(first, &run{records: []store.Record{p.thing("thing/used", `{}`, marked, withUniqueId("u-1"))}})
	p.complete(first, user(to("thing/used")))
	p.drop(first)

	second := p.scan()
	p.complete(second, &run{records: []store.Record{p.thing("thing/used", `{}`, marked, withUniqueId("u-2"))}})
	p.complete(second, user())
	p.drop(second)
	p.wantStored(false, "thing/used")
	var logged []change.Type
	for _, entry := range p.periods(second) {
		if entry.resourceId == "thing/used" {
			logged = append(logged, entry.changeType)
		}
	}
	if len(logged) != 2 || logged[0] != change.Replaced || logged[1] != change.Deleted {
		t.Errorf("the scan logged %v of the item, want Replaced and Deleted", logged)
	}
}

// markThatGoes covers an item that arrives without its mark: it stays, and the store
// gives it back without one, and with one when the mark arrives again.
func markThatGoes(t *testing.T, p *played) {
	t.Helper()

	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{}`, marked)}})
	scanId := p.scan()
	p.complete(scanId, &run{records: []store.Record{p.thing("thing/a", `{}`)}})
	p.drop(scanId)
	if got, found := p.current(provider, "thing/a"); !found || got.KeepIfReferenced {
		t.Errorf("the store has the item: %t, marked: %t, want it without the mark", found, got.KeepIfReferenced)
	}
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{}`, marked)}})
	if got, found := p.current(provider, "thing/a"); !found || !got.KeepIfReferenced {
		t.Errorf("the store has the item: %t, marked: %t, want it with the mark again", found, got.KeepIfReferenced)
	}
}

// dropWithoutALock covers a scan that holds no lock: it drops nothing.
func dropWithoutALock(t *testing.T, p *played) {
	t.Helper()

	first := p.scan()
	p.complete(first, &run{records: []store.Record{p.thing("thing/unused", `{}`, marked)}})
	second := p.scan()
	for _, scanId := range []int64{first, second} {
		if err := p.store.DropUnreferenced(t.Context(), scanId, p.clock.next()); !errors.Is(err, store.ErrNoLock) {
			t.Errorf("DropUnreferenced for scan %d gave %v, want ErrNoLock", scanId, err)
		}
	}
	p.wantStored(true, "thing/unused")
}

// markedParent covers an item that only its child refers to, by the child's
// ParentResourceId: it stays while the child exists, and is deleted with it.
func markedParent(t *testing.T, p *played) {
	t.Helper()

	first := p.scan()
	parent := &run{records: []store.Record{p.thing("thing/parent", `{}`, marked)}}
	p.complete(first, parent)
	child := p.thing("other/child", `{}`, ofOther, func(record *store.Record) { record.ParentResourceId = "thing/parent" })
	p.complete(first, &run{collector: "t.other", records: []store.Record{child}})
	p.drop(first)
	p.wantStored(true, "thing/parent", "other/child")

	second := p.scan()
	p.complete(second, &run{records: parent.records})
	p.complete(second, &run{collector: "t.other"})
	ended := p.drop(second)
	p.wantStored(false, "thing/parent", "other/child")
	logged := p.periods(second)
	if want := (period{change.Deleted, "thing/parent", "", logged[0].start, ended}); len(logged) != 2 || logged[1] != want {
		t.Errorf("the scan logged %v, want %v last", logged, want)
	}
}

// markedInARing covers marked items of two types that refer to each other, and to which
// nothing else refers: they are not in use.
func markedInARing(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.complete(scanId, &run{records: []store.Record{p.thing("thing/a", `{}`, marked, to("other/b"))}})
	p.complete(scanId, &run{collector: "t.other", records: []store.Record{p.thing("other/b", `{}`, ofOther, marked, to("thing/a"))}})
	p.drop(scanId)
	p.wantStored(false, "thing/a", "other/b")
}

// markedWithoutUniqueId covers an item with no unique ID: a null in another resource does
// not name it, and neither does the name of a member.
func markedWithoutUniqueId(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.complete(scanId, &run{records: []store.Record{p.thing("thing/a", `{}`, marked), p.thing("thing/b", `{}`, marked, withUniqueId("u-b"))}})
	p.complete(scanId, &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{"Target":null,"Text":"null","u-b":"a name"}`, ofOther)}})
	p.drop(scanId)
	p.wantStored(false, "thing/a", "thing/b")
}

// guest is a Sub Account that others share items with.
const guest = "444455556666"

// ofGuest makes a record one that the guest sends.
func ofGuest(record *store.Record) { record.SubAccountId = guest }

// ownedByTheHost makes a record one of an item that the suite's own Sub Account owns.
func ownedByTheHost(record *store.Record) { record.OwnerAccountId = "111122223333" }

// sharedByAccounts covers an item that its owner shares with another Sub Account: once the
// owner has sent it, the row stays the owner's, whoever is scanned next, and no scan logs a
// change of it. The unread calls of the record that is left out still count.
func sharedByAccounts(t *testing.T, p *played) {
	t.Helper()

	asGuest := &run{subAccount: guest, records: []store.Record{p.thing("thing/shared", `{"Seen":"by the guest"}`, ofGuest, ownedByTheHost, func(record *store.Record) {
		record.Unread = []byte(`["t:GetThing"]`)
	})}}
	asOwner := &run{records: []store.Record{p.thing("thing/shared", `{"Seen":"by the owner"}`)}}
	owned := func() {
		t.Helper()
		if got, found := p.current(provider, "thing/shared"); !found || got.SubAccountId == guest {
			t.Errorf("the store has the item: %t, as %+v, want the owner's", found, got)
		}
	}
	p.complete(p.scan(), asGuest)
	p.complete(p.scan(), asOwner)
	owned()
	for range 2 {
		scanId := p.scan()
		p.complete(scanId, asGuest)
		p.drop(scanId)
		owned()
		p.wantPeriods(scanId)
		if runs, err := p.store.UnitRuns(t.Context(), scanId); err != nil || len(runs) != 1 || runs[0].RecordCount != 1 || runs[0].UnreadCount != 1 {
			t.Errorf("UnitRuns gave %+v and the error %v, want one row with a record and an unread call", runs, err)
		}
	}
	scanId := p.scan()
	p.complete(scanId, asOwner)
	p.wantPeriods(scanId)
}

// sharedByAnOwnerThatHasItNot covers a shared item that the inventory does not have from its
// owner: because the owner's is gone, and because the one there is of another provider.
func sharedByAnOwnerThatHasItNot(t *testing.T, p *played) {
	t.Helper()

	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/gone", `{}`)}})
	p.complete(p.scan(), &run{})
	scanId := p.scan()
	p.complete(scanId, &run{provider: "Another", records: []store.Record{p.thing("thing/other", `{}`)}})
	p.complete(scanId, &run{subAccount: guest, records: []store.Record{
		p.thing("thing/gone", `{}`, ofGuest, ownedByTheHost), p.thing("thing/other", `{}`, ofGuest, ownedByTheHost),
	}})
	p.wantStored(true, "thing/gone", "thing/other")
}

// sharedByTheProvider covers an item of the provider that two Sub Accounts send with the one
// ResourceId: the last one has the row, and a name in the first keeps it. It stays where the
// one that had it no longer sends it.
func sharedByTheProvider(t *testing.T, p *played) {
	t.Helper()

	list := func(edit ...func(*store.Record)) []store.Record {
		return []store.Record{p.thing("thing/list", `{}`, append(edit, marked, withUniqueId("pl-1"))...)}
	}
	first := p.scan()
	p.complete(first, &run{collector: "t.other", records: []store.Record{p.thing("other/user", `{"List":"pl-1"}`, ofOther)}})
	p.complete(first, &run{records: list()})
	p.complete(first, &run{subAccount: guest, records: list(ofGuest)})
	p.drop(first)
	p.wantStored(true, "thing/list")

	second := p.scan()
	p.complete(second, &run{records: list()})
	p.complete(second, &run{subAccount: guest})
	p.drop(second)
	p.wantStored(true, "thing/list")
	p.wantPeriods(second)
}

// dropBesideAnotherScan covers a scan of another Sub Account that runs at the same time: its
// items stay, because its references can still come.
func dropBesideAnotherScan(t *testing.T, p *played) {
	t.Helper()

	first := p.scan()
	p.complete(first, &run{subAccount: guest, records: []store.Record{
		p.thing("thing/elsewhere", `{}`, marked, ofGuest),
	}})
	second, err := p.store.BeginScan(t.Context(), store.NewScan{Started: p.clock.next()})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	p.complete(second, &run{records: []store.Record{p.thing("thing/here", `{}`, marked)}})
	p.drop(second)
	p.wantStored(true, "thing/elsewhere")
	p.wantStored(false, "thing/here")
}

// namedAtAnotherProvider covers a text in a resource of another service provider that is by
// chance the unique ID of an item, or its parent's ResourceId: it does not name that item.
func namedAtAnotherProvider(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.complete(scanId, &run{records: []store.Record{p.thing("thing/a", `{}`, marked, withUniqueId("u-1"))}})
	p.complete(scanId, &run{provider: "Another", records: []store.Record{p.thing("thing/b", `{}`, marked, withUniqueId("u-2"))}})
	p.complete(scanId, &run{provider: "Another", collector: "t.other", records: []store.Record{
		p.thing("other/user", `{"Name":"u-1"}`, ofOther), p.thing("other/child", `{}`, ofOther, func(record *store.Record) { record.ParentResourceId = "thing/a" }),
	}})
	p.drop(scanId)
	p.wantStored(false, "thing/a")
}

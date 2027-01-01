package storetest

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

func resourceTests() map[string]func(*testing.T, *played) {
	return map[string]func(*testing.T, *played){
		"TheResourcesThatHadAnId":       knownResources,
		"TheRenamesOfAResource":         renames,
		"AResourceAsOfAScan":            resourceAsOf,
		"AResourceOfNowEqualsTheView":   resourceEqualsTheView,
		"TheTargetsOfAnEarlierVersion":  earlierTargets,
		"TheRelationshipsOfAResource":   relatedResources,
		"TheHistoryOfAResource":         resourceHistory,
		"ProvidersShareAnIdInRelations": relatedOfTwoProviders,
		"TheRelationshipsByUniqueId":    relatedByUniqueId,
		"AResourceReadAfterClose":       resourceAfterClose,
	}
}

// refersTo gives a record edges, each from a property path to a ResourceId.
func refersTo(pathsAndTargets ...string) func(*store.Record) {
	return func(record *store.Record) {
		for at := 0; at < len(pathsAndTargets); at += 2 {
			record.Relationships = append(record.Relationships, change.Edge{
				PropertyPath: pathsAndTargets[at], RelationshipType: "References", TargetResourceId: pathsAndTargets[at+1],
			})
		}
	}
}

func under(parent string) func(*store.Record) {
	return func(record *store.Record) { record.ParentResourceId = parent }
}

func ofType(resourceType string) func(*store.Record) {
	return func(record *store.Record) { record.ResourceType = resourceType }
}

// known returns the resources with an ID, which must be as many as wanted.
func (p *played) known(id string, wanted int) []store.Known {
	p.t.Helper()

	found, err := p.store.Known(p.t.Context(), id)
	if err != nil || len(found) != wanted {
		p.t.Fatalf("Known(%q) gave %v with the error %v, want %d", id, found, err, wanted)
	}
	return found
}

// rows returns some columns of a list, each row as its JSON values with spaces between,
// without quotes and with a hyphen for null.
func rows(list store.List, columns ...string) []string {
	texts := []string{}
	for _, row := range list.Rows {
		var cells []string
		for _, name := range columns {
			cells = append(cells, string(row.Value(name)))
		}
		texts = append(texts, strings.NewReplacer(`"`, "", "null", "-").Replace(strings.Join(cells, " ")))
	}
	return texts
}

// knownResources covers the lookup by ResourceId and by unique ID, for resources that
// exist, that are gone, and that have another ResourceId since.
func knownResources(t *testing.T, p *played) {
	t.Helper()

	one := p.scan()
	p.complete(one, &run{records: []store.Record{
		p.thing("thing/a", `{}`, withUniqueId("u-1")), p.thing("thing/b", `{}`, withUniqueId("u-2")), p.thing("thing/c", `{}`, withUniqueId("thing/a")),
	}})
	two := p.scan()
	p.complete(two, &run{records: []store.Record{p.thing("thing/b", `{}`, withUniqueId("u-3")), p.thing("thing/d", `{}`, withUniqueId("u-1"))}})

	const nowhere = 0
	withoutKeys := func(found []store.Known) []store.Known {
		for at := range found {
			if found[at].ResourceKey == nowhere {
				t.Errorf("%s has no ResourceKey", found[at].ResourceId)
			}
			found[at].ResourceKey = nowhere
		}
		return found
	}
	a := store.Known{ServiceProviderName: provider, ResourceId: "thing/a", FirstSeenScanId: one, LastSeenScanId: one, DeletedScanId: two}
	b := store.Known{ServiceProviderName: provider, ResourceId: "thing/b", FirstSeenScanId: one, LastSeenScanId: one, DeletedScanId: two}
	again := store.Known{ServiceProviderName: provider, ResourceId: "thing/b", FirstSeenScanId: two, LastSeenScanId: two}
	c := store.Known{ServiceProviderName: provider, ResourceId: "thing/c", FirstSeenScanId: one, LastSeenScanId: one, DeletedScanId: two}
	d := store.Known{ServiceProviderName: provider, ResourceId: "thing/d", FirstSeenScanId: two, LastSeenScanId: two}
	p.complete(two, &run{collector: "z.quota", types: []string{store.QuotaType}, records: []store.Record{p.quota("q", `"QuotaLimit":5`)}})
	for id, want := range map[string][]store.Known{
		"quota/q": {},
		"thing/a": {a, c},
		"thing/b": {b, again},
		"thing/d": {d},
		"u-1":     {a, d},
		"u-3":     {again},
		"THING/D": {},
		"":        {},
	} {
		if got := withoutKeys(p.known(id, len(want))); !slices.Equal(got, want) {
			t.Errorf("Known(%q) gave %+v, want %+v", id, got, want)
		}
	}
	for scanId, want := range map[int64]bool{one - 1: false, one: true, two: false, store.Latest: false} {
		if got := b.ExistedAt(scanId); got != want {
			t.Errorf("ExistedAt(%d) is %t for the resource that was replaced, want %t", scanId, got, want)
		}
	}
}

// resourceAsOf covers As-of under "Views and queries" in the design's section "Data model":
// the state at scan S is the version that S wrote or left as it was.
func resourceAsOf(t *testing.T, p *played) {
	t.Helper()

	unread := func(record *store.Record) { record.Unread = jsontext.Value(`["t:GetThing"]`) }
	named := func(record *store.Record) { record.ResourceName, record.AvailabilityZone = "first", "r-1a" }
	before := p.scan()
	one := p.scan()
	p.complete(one, &run{records: []store.Record{p.thing("thing/a", `{"Size":1}`, tagged("env", "dev"), named, refersTo("Target", "thing/b"))}})
	two := p.scan()
	three := p.scan()
	p.complete(three, &run{records: []store.Record{p.thing("thing/a", `{"Size":2}`, unread)}})
	four := p.scan()
	p.complete(four, &run{})

	key := p.known("thing/a", 1)[0].ResourceKey
	columns := []string{"ResourceId", "VersionNumber", "ResourceName", "AvailabilityZone", "Tags", "Properties", "Unread", "Relationships", "FirstSeenScanId", "LastSeenScanId"}
	first := `thing/a 1 first r-1a {env:dev} {Size:1} - [{PropertyPath:Target,RelationshipType:References,TargetResourceId:thing/b,TargetResourceType:-}] 2 -`
	for scanId, want := range map[int64][]string{
		before:       {},
		one:          {first},
		two:          {first},
		three:        {`thing/a 2 - - - {Size:2} [t:GetThing] [] 2 4`},
		four:         {},
		store.Latest: {},
	} {
		got, err := p.store.ResourceAsOf(t.Context(), key, scanId)
		if err != nil {
			t.Fatalf("ResourceAsOf(%d) gave the error %v", scanId, err)
		}
		if !slices.Equal(rows(got, columns...), want) {
			t.Errorf("as of scan %d the resource is\n%v, want\n%v", scanId, rows(got, columns...), want)
		}
	}
	if none, err := p.store.ResourceAsOf(t.Context(), key+1000, one); err != nil || len(none.Rows) != 0 {
		t.Errorf("a resource that never was is %v with the error %v", none, err)
	}
}

// resourceEqualsTheView covers the resource as it is now: it has what the view
// CurrentResource, which the design calls the contract, has of it, in every column.
func resourceEqualsTheView(t *testing.T, p *played) {
	t.Helper()

	full := func(record *store.Record) {
		record.ResourceName, record.AvailabilityZone, record.CreatedTime = "name", "r-1a", "2026-01-02T03:04:05Z"
		record.ManagedBy, record.OwnerAccountId, record.OwnerAccountName = "OtherAccount", "444455556666", "owner"
		record.Unread = jsontext.Value(`["t:GetThing"]`)
	}
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Size":1}`)}})
	p.complete(p.scan(), &run{region: "r-1", records: []store.Record{
		p.thing("thing/b", `{"Size":2}`, tagged("env", "dev"), full, withUniqueId("u-1"), under("thing/a"), refersTo("Target", "thing/a")),
	}})
	p.scan()

	listed, err := p.store.Resources(t.Context(), store.ResourceFilter{})
	if err != nil || len(listed.Rows) != 2 {
		t.Fatalf("Resources gave %d resources with the error %v, want 2", len(listed.Rows), err)
	}
	for _, want := range listed.Rows {
		var resourceId string
		if err := json.Unmarshal(want.Value("ResourceId"), &resourceId); err != nil {
			t.Fatal(err)
		}
		got, err := p.store.ResourceAsOf(t.Context(), p.known(resourceId, 1)[0].ResourceKey, store.Latest)
		if err != nil || len(got.Rows) != 1 {
			t.Fatalf("ResourceAsOf gave %v with the error %v", got, err)
		}
		if columns := append(slices.Clone(listed.Columns), "Relationships"); !slices.Equal(got.Columns, columns) {
			t.Fatalf("the columns are %v, want %v", got.Columns, columns)
		}
		if got, want := rows(got, listed.Columns...), rows(store.List{Rows: []store.Row{want}}, listed.Columns...); !slices.Equal(got, want) {
			t.Errorf("the resource is\n%v, want\n%v", got, want)
		}
	}
}

// earlierTargets covers the second half of As-of: each edge resolves to whichever resource
// holds the target ResourceId at that scan, or to nothing.
func earlierTargets(t *testing.T, p *played) {
	t.Helper()

	source := p.thing("thing/a", `{}`, refersTo("Target", "other/x"))
	play := func(target ...store.Record) int64 {
		scanId := p.scan()
		p.complete(scanId, &run{records: []store.Record{source}})
		p.complete(scanId, &run{collector: "z.other", types: []string{"T::Other", "T::Third"}, records: target})
		return scanId
	}
	absent := play()
	other := play(p.thing("other/x", `{}`, ofType("T::Other")))
	gone := play()
	third := play(p.thing("other/x", `{}`, ofType("T::Third")))

	key := p.known("thing/a", 1)[0].ResourceKey
	for scanId, want := range map[int64]string{absent: "-", other: "T::Other", gone: "-", third: "T::Third", store.Latest: "T::Third"} {
		got, err := p.store.ResourceAsOf(t.Context(), key, scanId)
		if err != nil {
			t.Fatalf("ResourceAsOf(%d) gave the error %v", scanId, err)
		}
		edge := []string{"[{PropertyPath:Target,RelationshipType:References,TargetResourceId:other/x,TargetResourceType:" + want + "}]"}
		if !slices.Equal(rows(got, "Relationships"), edge) {
			t.Errorf("as of scan %d the edges are %v, want %v", scanId, rows(got, "Relationships"), edge)
		}
	}
}

// relatedResources covers the relationships of a resource: only those of current versions,
// each with its direction, in the order that Related promises.
func relatedResources(t *testing.T, p *played) {
	t.Helper()

	other := ofType("T::Other")
	one := p.scan()
	p.complete(one, &run{region: "r-1", records: []store.Record{
		p.thing("thing/hub", `{}`, refersTo("Old", "thing/z")), p.thing("thing/was", `{}`, refersTo("Hub", "thing/hub")), p.thing("thing/gone", `{}`, refersTo("Hub", "thing/hub")),
	}})
	p.complete(one, &run{collector: "z.other", records: []store.Record{p.thing("other/gone", `{}`, other, under("thing/hub"))}})
	two := p.scan()
	p.complete(two, &run{region: "r-1", records: []store.Record{
		p.thing("thing/hub", `{}`, refersTo("B", "thing/z", "A", "thing/z", "C", "nowhere", "A", "z/top"), under("z/top")),
		p.thing("thing/z", `{}`), p.thing("thing/was", `{}`), p.thing("thing/user", `{}`, refersTo("Hubs[*]", "thing/hub", "Hub", "thing/hub")),
	}})
	p.complete(two, &run{collector: "z.other", records: []store.Record{
		p.thing("z/top", `{}`, other), p.thing("z/user", `{}`, other, refersTo("Hub", "thing/hub")), p.thing("other/child", `{}`, other, under("thing/hub")),
	}})

	parent := "parent thing/hub T::Thing r-1 - - z/top T::Other"
	out := []string{
		"out thing/hub T::Thing r-1 References C nowhere -",
		"out thing/hub T::Thing r-1 References A z/top T::Other",
		"out thing/hub T::Thing r-1 References A thing/z T::Thing",
		"out thing/hub T::Thing r-1 References B thing/z T::Thing",
	}
	in := []string{
		"in z/user T::Other - References Hub thing/hub T::Thing",
		"in thing/user T::Thing r-1 References Hub thing/hub T::Thing",
		"in thing/user T::Thing r-1 References Hubs[*] thing/hub T::Thing",
	}
	child := "child other/child T::Other - - - thing/hub T::Thing"
	key := p.known("thing/hub", 1)[0].ResourceKey
	for name, test := range map[string]struct {
		filter store.RelatedFilter
		want   []string
	}{
		"both":    {store.RelatedFilter{Out: true, In: true}, slices.Concat([]string{parent}, out, in, []string{child})},
		"out":     {store.RelatedFilter{Out: true}, append([]string{parent}, out...)},
		"in":      {store.RelatedFilter{In: true}, append(slices.Clone(in), child)},
		"neither": {store.RelatedFilter{}, []string{}},
	} {
		listed, err := p.store.Related(t.Context(), key, test.filter)
		if err != nil {
			t.Fatalf("%s: Related gave the error %v", name, err)
		}
		got := rows(listed, "Direction", "ResourceId", "ResourceType", "RegionId", "RelationshipType", "PropertyPath", "TargetResourceId", "TargetResourceType")
		if !slices.Equal(got, test.want) {
			t.Errorf("%s lists\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(test.want, "\n"))
		}
		columns := []string{
			"Direction", "ServiceProviderName", "SubAccountId", "RegionId", "ResourceId", "ResourceType",
			"RelationshipType", "PropertyPath", "TargetResourceId", "TargetResourceType",
		}
		if !slices.Equal(listed.Columns, columns) {
			t.Errorf("%s has the columns %v, want %v", name, listed.Columns, columns)
		}
	}
	gone, err := p.store.Related(t.Context(), p.known("thing/gone", 1)[0].ResourceKey, store.RelatedFilter{Out: true, In: true})
	if err != nil || len(gone.Rows) != 0 {
		t.Errorf("a resource that is gone has the relationships %v, with the error %v", gone, err)
	}
}

// relatedOfTwoProviders covers a ResourceId that two service providers have: an edge is to
// the resource of its own provider, as in the view CurrentRelationship.
func relatedOfTwoProviders(t *testing.T, p *played) {
	t.Helper()

	records := func(size string) []store.Record {
		return []store.Record{p.thing("thing/hub", size), p.thing("thing/user", size, refersTo("Hub", "thing/hub")), p.thing("thing/part", size, under("thing/hub"))}
	}
	one := p.scan()
	p.complete(one, &run{records: records(`{"Size":1}`)})
	others := append(records(`{"Size":2}`), p.thing("thing/far", `{}`, refersTo("Far", "thing/only")))
	others[0].ResourceType = "T::Other"
	p.complete(one, &run{provider: "Other", types: []string{"T::Thing", "T::Other"}, records: others})
	p.complete(one, &run{collector: "z.other", records: []store.Record{p.thing("thing/only", `{}`, ofType("T::Other"))}})

	for _, hub := range p.known("thing/hub", 2) {
		listed, err := p.store.Related(t.Context(), hub.ResourceKey, store.RelatedFilter{Out: true, In: true})
		want := []string{"in " + hub.ServiceProviderName + " thing/user", "child " + hub.ServiceProviderName + " thing/part"}
		if got := rows(listed, "Direction", "ServiceProviderName", "ResourceId"); err != nil || !slices.Equal(got, want) {
			t.Errorf("the relationships in %s are %v with the error %v, want %v", hub.ServiceProviderName, got, err, want)
		}
	}
	for _, user := range p.known("thing/user", 2) {
		asOf, err := p.store.ResourceAsOf(t.Context(), user.ResourceKey, one)
		resourceType := map[string]string{provider: "T::Thing", "Other": "T::Other"}[user.ServiceProviderName]
		want := []string{"[{PropertyPath:Hub,RelationshipType:References,TargetResourceId:thing/hub,TargetResourceType:" + resourceType + "}]"}
		if got := rows(asOf, "Relationships"); err != nil || !slices.Equal(got, want) {
			t.Errorf("the edges in %s are %v with the error %v, want %v", user.ServiceProviderName, got, err, want)
		}
	}
	listed, err := p.store.Related(t.Context(), p.known("thing/only", 1)[0].ResourceKey, store.RelatedFilter{In: true})
	if got, want := rows(listed, "Direction", "ServiceProviderName", "ResourceId"), []string{"in Other thing/far"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("the edge from another provider is %v with the error %v, want %v", got, err, want)
	}
}

// relatedByUniqueId covers an edge that names its target by the unique ID alone: it leads to
// the one resource with that ID in the source's service provider and Region, at the scan
// that is asked for. Where there is none, or there are several, the ID stays as it is.
func relatedByUniqueId(t *testing.T, p *played) {
	t.Helper()

	user := func(resourceId string) store.Record {
		return p.thing(resourceId, `{}`, refersTo("A", "u-hub", "B", "u-twin", "C", "u-none", "D", "u-far", "E", "u-quota", "F", "thing/hub"))
	}
	play := func(hub ...store.Record) int64 {
		scanId := p.scan()
		p.complete(scanId, &run{region: "r-1", records: append(hub, user("thing/user"),
			p.thing("thing/twin-1", `{}`, withUniqueId("u-twin")), p.thing("thing/twin-2", `{}`, withUniqueId("u-twin")))})
		p.complete(scanId, &run{region: "r-2", records: []store.Record{user("thing/user-2"), p.thing("thing/far", `{}`, withUniqueId("u-far"))}})
		p.complete(scanId, &run{region: "r-1", provider: "Other", records: []store.Record{user("thing/user-3")}})
		quota := p.quota("q", `"QuotaLimit":5`)
		quota.UniqueId = "u-quota"
		p.complete(scanId, &run{region: "r-1", collector: "z.quota", types: []string{store.QuotaType}, records: []store.Record{quota}})
		return scanId
	}
	hubId := "thing/hub"
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/global", `{}`, refersTo("A", "u-world")), p.thing("thing/world", `{}`, withUniqueId("u-world"))}})
	if got := p.edgesAsOf(p.known("thing/global", 1)[0].ResourceKey, store.Latest); !slices.Equal(got, []string{"A thing/world T::Thing"}) {
		t.Errorf("the edge between two resources in no Region is %v, want thing/world", got)
	}
	p.complete(p.scan(), &run{region: "r-9", records: []store.Record{
		p.thing("thing/sorted", `{}`, refersTo("A", "a-id", "A", "z-id")), p.thing("thing/last", `{}`, withUniqueId("a-id")), p.thing("thing/first", `{}`, withUniqueId("z-id")),
	}})
	if got, want := p.edgesAsOf(p.known("thing/sorted", 1)[0].ResourceKey, store.Latest), []string{"A thing/first T::Thing", "A thing/last T::Thing"}; !slices.Equal(got, want) {
		t.Errorf("the edges are %v, want %v: the order is that of the ResourceIds", got, want)
	}
	one := play(p.thing(hubId, `{}`, withUniqueId("u-hub")), p.thing("thing/misled", `{}`, withUniqueId(hubId)))
	two := play()
	three := play(p.thing("thing/new", `{}`, withUniqueId("u-hub")))

	targets := func(hub, byId string) []string {
		return []string{"A " + hub, "B u-twin -", "C u-none -", "D u-far -", "E u-quota -", "F " + byId}
	}
	const found, absent = "thing/hub T::Thing", "u-hub -"
	userKey := p.known("thing/user", 1)[0].ResourceKey
	for scanId, want := range map[int64][]string{
		one: targets(found, found), two: targets(absent, "thing/hub -"), three: targets("thing/new T::Thing", "thing/hub -"),
		store.Latest: targets("thing/new T::Thing", "thing/hub -"),
	} {
		if got := p.edgesAsOf(userKey, scanId); !slices.Equal(got, want) {
			t.Errorf("as of scan %d the edges are %v, want %v", scanId, got, want)
		}
	}
	for id, want := range map[string][]string{
		"thing/user":   {"out A thing/new T::Thing", "out B u-twin -", "out C u-none -", "out D u-far -", "out E u-quota -", "out F thing/hub -"},
		"thing/user-2": {"out A u-hub -", "out B u-twin -", "out C u-none -", "out D thing/far T::Thing", "out E u-quota -", "out F thing/hub -"},
		"thing/user-3": {"out A u-hub -", "out B u-twin -", "out C u-none -", "out D u-far -", "out E u-quota -", "out F thing/hub -"},
		"thing/new":    {"in A thing/new T::Thing"},
		"thing/twin-1": {},
	} {
		listed, err := p.store.Related(t.Context(), p.known(id, 1)[0].ResourceKey, store.RelatedFilter{Out: true, In: true})
		got := rows(listed, "Direction", "PropertyPath", "TargetResourceId", "TargetResourceType")
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("the relationships of %s are %v with the error %v, want %v", id, got, err, want)
		}
	}
}

// edgesAsOf returns the edges of a resource as of a scan, each as its path, its target and
// the target's type.
func (p *played) edgesAsOf(resourceKey, scanId int64) []string {
	p.t.Helper()

	asOf, err := p.store.ResourceAsOf(p.t.Context(), resourceKey, scanId)
	if err != nil || len(asOf.Rows) != 1 {
		p.t.Fatalf("ResourceAsOf(%d) gave %d resources with the error %v, want one", scanId, len(asOf.Rows), err)
	}
	var edges []struct {
		PropertyPath, TargetResourceId string
		TargetResourceType             *string
	}
	if err := json.Unmarshal(asOf.Rows[0].Value("Relationships"), &edges); err != nil {
		p.t.Fatalf("read the edges: %v", err)
	}
	texts := []string{}
	for _, edge := range edges {
		targetType := "-"
		if edge.TargetResourceType != nil {
			targetType = *edge.TargetResourceType
		}
		texts = append(texts, edge.PropertyPath+" "+edge.TargetResourceId+" "+targetType)
	}
	return texts
}

// resourceHistory covers the changes of a resource: a renamed one has those from under its
// earlier ResourceIds, and one that is gone has the change that says so.
func resourceHistory(t *testing.T, p *played) {
	t.Helper()

	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Size":1}`, withUniqueId("u-1")), p.thing("thing/x", `{}`, withUniqueId("u-9"))}})
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Size":2}`, withUniqueId("u-1")), p.thing("thing/x", `{}`, withUniqueId("u-8"))}})
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/b", `{"Size":3}`, withUniqueId("u-1")), p.thing("thing/x", `{}`, withUniqueId("u-8"))}})
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/c", `{"Size":3}`, withUniqueId("u-1"))}})

	five := p.scan()
	p.complete(five, &run{records: []store.Record{}})
	p.complete(five, &run{region: "r-2", records: []store.Record{p.thing("thing/m", `{"Size":3}`, withUniqueId("u-1"))}})

	for id, want := range map[string][]string{
		"thing/m": {
			"5 Moved thing/m thing/c", "4 Renamed thing/c thing/b", "3 Modified thing/b -", "3 Renamed thing/b thing/a", "2 Modified thing/a -", "1 Discovered thing/a -",
		},
		"thing/a": {"3 Renamed thing/b thing/a", "2 Modified thing/a -", "1 Discovered thing/a -"},
		"thing/b": {
			"4 Renamed thing/c thing/b", "3 Modified thing/b -", "3 Renamed thing/b thing/a", "2 Modified thing/a -", "1 Discovered thing/a -",
		},
		"thing/c": {
			"5 Moved thing/m thing/c", "4 Renamed thing/c thing/b", "3 Modified thing/b -", "3 Renamed thing/b thing/a", "2 Modified thing/a -", "1 Discovered thing/a -",
		},
		"thing/x": {"4 Deleted thing/x -", "2 Replaced thing/x -", "1 Discovered thing/x -"},
		"nobody":  {},
	} {
		found, err := p.store.Known(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		var keys []int64
		for _, one := range found {
			keys = append(keys, one.ResourceKey)
		}
		listed, err := p.store.History(t.Context(), keys)
		if err != nil {
			t.Fatalf("History gave the error %v", err)
		}
		if got := rows(listed, "ScanId", "ChangeType", "ResourceId", "PreviousResourceId"); !slices.Equal(got, want) {
			t.Errorf("the history of %s is\n%s\nwant\n%s", id, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if len(listed.Columns) != 16 {
			t.Errorf("the history has %d columns, want those of ChangeLog", len(listed.Columns))
		}
	}
}

// renames covers the rows that renames and moves join, of several resources at once.
func renames(t *testing.T, p *played) {
	t.Helper()

	for _, id := range []string{"a", "b", "a", "c"} {
		p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/"+id, `{}`, withUniqueId("u-1")), p.thing("thing/x", `{}`, withUniqueId("x-"+id))}})
	}
	moved := p.scan()
	p.complete(moved, &run{records: []store.Record{}})
	p.complete(moved, &run{region: "r-2", records: []store.Record{p.thing("thing/m", `{}`, withUniqueId("u-1"))}})

	chain := p.known("u-1", 5)
	replaced := p.known("thing/x", 4)
	asked := []int64{replaced[1].ResourceKey, chain[4].ResourceKey, chain[0].ResourceKey, chain[2].ResourceKey}
	got, err := p.store.Renames(t.Context(), asked)
	want := map[int64][]store.Known{asked[0]: replaced[1:2], asked[1]: chain, asked[2]: chain, asked[3]: chain}
	if err != nil || !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("Renames gave %+v with the error %v, want %+v", got, err, want)
	}
	// The Region that a resource moved to was read before a try that failed found the
	// resource in the other one, so the store got the later row first.
	last := p.scan()
	p.complete(last, &run{region: "r-3", records: []store.Record{p.thing("later", `{}`, withUniqueId("u-2"))}})
	p.complete(last, &run{region: "r-4", outcome: store.Failed, records: []store.Record{p.thing("earlier", `{}`, withUniqueId("u-2"))}})
	p.complete(last, &run{region: "r-4", records: []store.Record{}})
	later, earlier := p.known("later", 1)[0], p.known("earlier", 1)[0]
	if later.ResourceKey > earlier.ResourceKey {
		t.Fatal("the later row was stored last, so this proves nothing")
	}
	got, err = p.store.Renames(t.Context(), []int64{later.ResourceKey})
	if err != nil || !slices.Equal(got[later.ResourceKey], []store.Known{earlier, later}) {
		t.Errorf("Renames gave %+v with the error %v, want the earlier and then the later", got, err)
	}
	if got, err = p.store.Renames(t.Context(), nil); err != nil || len(got) != 0 {
		t.Errorf("Renames of nothing gave %+v with the error %v", got, err)
	}
}

// resourceAfterClose covers these reads on a store that was closed.
func resourceAfterClose(t *testing.T, p *played) {
	t.Helper()

	if err := p.store.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	_, known := p.store.Known(t.Context(), "a")
	_, renames := p.store.Renames(t.Context(), nil)
	_, asOf := p.store.ResourceAsOf(t.Context(), 1, 1)
	_, related := p.store.Related(t.Context(), 1, store.RelatedFilter{})
	_, history := p.store.History(t.Context(), nil)
	for name, err := range map[string]error{"Known": known, "Renames": renames, "ResourceAsOf": asOf, "Related": related, "History": history} {
		if !errors.Is(err, store.ErrClosed) {
			t.Errorf("%s gave %v, want store.ErrClosed", name, err)
		}
	}
}

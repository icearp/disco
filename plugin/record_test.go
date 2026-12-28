package plugin_test

import (
	"encoding/json"
	"errors"
	"go/ast"
	"reflect"
	"slices"
	"testing"

	"github.com/icearp/disco/plugin"
)

// The three kinds of record that docs/architecture.md names under Provider contract.
var (
	_ plugin.Record = plugin.Resource{}
	_ plugin.Record = plugin.Quota{}
	_ plugin.Record = plugin.Complete{}
)

// TestJSONFormMatchesTheWireExample encodes the values of the wire example in
// docs/architecture.md, under Provider contract, and expects the example's own text: each
// member is named after its field, and a field that holds nothing is left out. The two
// quota cases are not in the example. They come from the design's comment on
// Quota.QuotaUsage, "nil when the provider does not report usage": a usage of zero must
// not read as no usage.
func TestJSONFormMatchesTheWireExample(t *testing.T) {
	t.Parallel()

	usage := 0.0
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{
			name:  "descriptor",
			value: plugin.Descriptor{Key: "aws", ContractVersion: "1.0"},
			want:  `{"Key":"aws","ContractVersion":"1.0"}`,
		},
		{
			name: "identity",
			value: plugin.Identity{
				PrincipalId:  "arn:aws:iam::123456789012:role/audit",
				SubAccountId: "123456789012",
			},
			want: `{"PrincipalId":"arn:aws:iam::123456789012:role/audit","SubAccountId":"123456789012"}`,
		},
		{
			name: "unit",
			value: plugin.Unit{
				CollectorId:  "aws.ec2.instance",
				PartitionId:  "aws",
				SubAccountId: "123456789012",
				RegionId:     "us-east-1",
			},
			want: `{"CollectorId":"aws.ec2.instance","PartitionId":"aws","SubAccountId":"123456789012","RegionId":"us-east-1"}`,
		},
		{
			name: "resource",
			value: plugin.Resource{
				ResourceId:   "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc",
				ResourceType: "AWS::EC2::Instance",
			},
			want: `{"ResourceId":"arn:aws:ec2:us-east-1:123456789012:instance/i-0abc","ResourceType":"AWS::EC2::Instance"}`,
		},
		{
			name:  "a quota whose usage is unknown",
			value: plugin.Quota{QuotaId: "q", QuotaLimit: 5},
			want:  `{"QuotaId":"q","QuotaLimit":5}`,
		},
		{
			name:  "a quota whose usage is zero",
			value: plugin.Quota{QuotaId: "q", QuotaLimit: 5, QuotaUsage: &usage},
			want:  `{"QuotaId":"q","QuotaLimit":5,"QuotaUsage":0}`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got, err := json.Marshal(c.value)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if string(got) != c.want {
				t.Errorf("encoded\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

// TestEveryMessageEncodesUnderItsFieldNames covers every message type of the package.
// docs/architecture.md, under CLI surface, says "JSON field names equal column IDs", and
// the field names are the column IDs. A message that holds nothing encodes as an empty
// object, as the wire example's shortened lines show.
func TestEveryMessageEncodesUnderItsFieldNames(t *testing.T) {
	t.Parallel()

	roots := []any{
		plugin.Descriptor{},
		plugin.Identity{},
		plugin.Partition{},
		plugin.SubAccount{},
		plugin.Region{},
		plugin.PermissionCheck{},
		plugin.Unit{},
		plugin.Resource{},
		plugin.Quota{},
		plugin.Complete{},
	}
	visited := map[string]bool{}
	for _, root := range roots {
		checkMessage(t, reflect.TypeOf(root), visited)
	}

	// KeyField is an argument of DerivedId and never crosses the wire.
	visited["KeyField"] = true
	for name, expr := range declaredTypes(t) {
		if _, isStruct := expr.(*ast.StructType); isStruct && ast.IsExported(name) && !visited[name] {
			t.Errorf("%s is an exported struct that this test does not reach: add it to the roots", name)
		}
	}
}

// checkMessage encodes one message type empty and full, then does the same for every
// message type it holds.
func checkMessage(t *testing.T, message reflect.Type, visited map[string]bool) {
	t.Helper()

	if visited[message.Name()] {
		return
	}
	visited[message.Name()] = true

	empty, err := json.Marshal(reflect.New(message).Elem().Interface())
	if err != nil {
		t.Fatalf("encode an empty %s: %v", message.Name(), err)
	}
	if string(empty) != "{}" {
		t.Errorf("an empty %s encodes as %s, want {}", message.Name(), empty)
	}

	full := reflect.New(message).Elem()
	fill(t, full)
	encoded, err := json.Marshal(full.Interface())
	if err != nil {
		t.Fatalf("encode a full %s: %v", message.Name(), err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		t.Fatalf("decode a full %s: %v", message.Name(), err)
	}
	var got, want []string
	for name := range members {
		got = append(got, name)
	}
	for field := range message.Fields() {
		want = append(want, field.Name)
		if nested := messageIn(field.Type); nested != nil {
			checkMessage(t, nested, visited)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("a full %s encodes the members %v, want its field names %v", message.Name(), got, want)
	}
}

// messageIn returns the struct type that a field's type is, points to or lists.
func messageIn(field reflect.Type) reflect.Type {
	for field.Kind() == reflect.Pointer || field.Kind() == reflect.Slice {
		field = field.Elem()
	}
	if field.Kind() == reflect.Struct {
		return field
	}
	return nil
}

// fill gives every part of a value something other than its zero value.
func fill(t *testing.T, value reflect.Value) {
	t.Helper()

	switch value.Kind() { //nolint:exhaustive // the default refuses every kind the test has no value for
	case reflect.String:
		value.SetString("x")
	case reflect.Bool:
		value.SetBool(true)
	case reflect.Float64:
		value.SetFloat(1.5)
	case reflect.Int32:
		value.SetInt(1)
	case reflect.Pointer:
		value.Set(reflect.New(value.Type().Elem()))
		fill(t, value.Elem())
	case reflect.Struct:
		for _, field := range value.Fields() {
			fill(t, field)
		}
	case reflect.Map:
		value.Set(reflect.MakeMap(value.Type()))
		value.SetMapIndex(reflect.ValueOf("k"), reflect.ValueOf("v"))
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			value.SetBytes([]byte(`{"a":1}`))
			return
		}
		value.Set(reflect.MakeSlice(value.Type(), 1, 1))
		fill(t, value.Index(0))
	default:
		t.Fatalf("no value to fill a %s with", value.Type())
	}
}

// TestContractValues pins the values that docs/architecture.md writes out under Provider
// contract: the two levels, a record cap of 16 MiB, and seven errors that are seven
// different values.
func TestContractValues(t *testing.T) {
	t.Parallel()

	if plugin.PerSubAccount != "PerSubAccount" || plugin.PerRegion != "PerRegion" {
		t.Errorf("levels are %q and %q, want PerSubAccount and PerRegion", plugin.PerSubAccount, plugin.PerRegion)
	}
	if plugin.MaxRecordBytes != 16<<20 {
		t.Errorf("MaxRecordBytes is %d, want 16 MiB", plugin.MaxRecordBytes)
	}

	contractErrors := []error{
		plugin.ErrAccessDenied,
		plugin.ErrNotEnabled,
		plugin.ErrUnsupported,
		plugin.ErrCredentialsExpired,
		plugin.ErrThrottled,
		plugin.ErrUnavailable,
		plugin.ErrRecordTooLarge,
	}
	for i, one := range contractErrors {
		for j, other := range contractErrors {
			if i != j && errors.Is(one, other) {
				t.Errorf("error %d (%v) is error %d (%v)", i, one, j, other)
			}
		}
	}
}

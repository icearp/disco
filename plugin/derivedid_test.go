package plugin_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/plugin"
)

// TestDerivedIdWritesTheGrammar checks the encoder against the grammar in
// docs/architecture.md, under Resource identity:
// disco:<ResourceType>[;<field>=<value>...]@<ParentResourceId>.
func TestDerivedIdWritesTheGrammar(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		resourceType string
		key          []plugin.KeyField
		parent       string
		want         string
	}{
		{
			name:         "no key",
			resourceType: "AWS::S3::BucketPolicy",
			parent:       "arn:aws:s3:::example-bucket",
			want:         "disco:AWS::S3::BucketPolicy@arn:aws:s3:::example-bucket",
		},
		{
			name:         "one key field",
			resourceType: "AWS::EC2::TransitGatewayRoute",
			key:          []plugin.KeyField{{Name: "DestinationCidrBlock", Value: "10.0.0.0/16"}},
			parent:       "arn:aws:ec2:us-east-1:111122223333:transit-gateway-route-table/tgw-rtb-EXAMPLE",
			want: "disco:AWS::EC2::TransitGatewayRoute;DestinationCidrBlock=10.0.0.0/16" +
				"@arn:aws:ec2:us-east-1:111122223333:transit-gateway-route-table/tgw-rtb-EXAMPLE",
		},
		{
			name:         "key fields keep the caller's order",
			resourceType: "T",
			key:          []plugin.KeyField{{Name: "b", Value: "2"}, {Name: "a", Value: "1"}},
			parent:       "p",
			want:         "disco:T;b=2;a=1@p",
		},
		{
			name:         "an empty key value",
			resourceType: "AWS::EC2::ClientVpnAuthorizationRule",
			key:          []plugin.KeyField{{Name: "AccessGroupId", Value: ""}},
			parent:       "arn:aws:ec2:us-east-1:111122223333:client-vpn-endpoint/cvpn-endpoint-EXAMPLE",
			want: "disco:AWS::EC2::ClientVpnAuthorizationRule;AccessGroupId=" +
				"@arn:aws:ec2:us-east-1:111122223333:client-vpn-endpoint/cvpn-endpoint-EXAMPLE",
		},
		{
			name:         "the four reserved characters in a value",
			resourceType: "T",
			key:          []plugin.KeyField{{Name: "n", Value: "a;b=c@d%e"}},
			parent:       "p",
			want:         "disco:T;n=a%3Bb%3Dc%40d%25e@p",
		},
		{
			name:         "the four reserved characters in a type and a field name",
			resourceType: "T;=@%",
			key:          []plugin.KeyField{{Name: ";=@%", Value: "v"}},
			parent:       "p",
			want:         "disco:T%3B%3D%40%25;%3B%3D%40%25=v@p",
		},
		{
			name:         "the parent is copied unchanged",
			resourceType: "T",
			parent:       "arn:aws:iam::111122223333:user/a;b=c@d%e",
			want:         "disco:T@arn:aws:iam::111122223333:user/a;b=c@d%e",
		},
		{
			name:         "a parent that is itself a derived ID",
			resourceType: "Child",
			key:          []plugin.KeyField{{Name: "k", Value: "v"}},
			parent:       "disco:Parent;k=v@arn:aws:s3:::example-bucket",
			want:         "disco:Child;k=v@disco:Parent;k=v@arn:aws:s3:::example-bucket",
		},
		{
			name:         "other characters are not encoded",
			resourceType: "T",
			key:          []plugin.KeyField{{Name: "n", Value: "a b/c:d,é\n"}},
			parent:       "p",
			want:         "disco:T;n=a b/c:d,é\n@p",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got, err := plugin.DerivedId(c.resourceType, c.key, c.parent)
			if err != nil {
				t.Fatalf("DerivedId(%q, %v, %q): %v", c.resourceType, c.key, c.parent, err)
			}
			if got != c.want {
				t.Errorf("DerivedId(%q, %v, %q)\n got %q\nwant %q", c.resourceType, c.key, c.parent, got, c.want)
			}
		})
	}
}

// TestDerivedIdRefusesAnEmptyTypeOrParent covers the two parts a derived ID cannot do
// without. A key may be empty, and so may a key field's value: the test above has both.
func TestDerivedIdRefusesAnEmptyTypeOrParent(t *testing.T) {
	t.Parallel()

	key := []plugin.KeyField{{Name: "k", Value: "v"}}
	cases := []struct {
		name         string
		resourceType string
		parent       string
	}{
		{name: "empty type", resourceType: "", parent: "arn:aws:s3:::example-bucket"},
		{name: "empty parent", resourceType: "AWS::S3::BucketPolicy", parent: ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got, err := plugin.DerivedId(c.resourceType, key, c.parent)
			if !errors.Is(err, plugin.ErrDerivedIdPart) {
				t.Errorf("DerivedId(%q, key, %q) gave error %v, want ErrDerivedIdPart", c.resourceType, c.parent, err)
			}
			if got != "" {
				t.Errorf("DerivedId(%q, key, %q) gave %q with its error, want no ID", c.resourceType, c.parent, got)
			}
		})
	}
}

// TestDerivedIdDecodesBackToItsParts builds derived IDs from random parts and decodes
// each with a decoder that only this test has. docs/architecture.md, under Decisions,
// says product code has no decoder and tests have one. The parts are valid UTF-8. Parts
// that are not are outside this test: encoding/json writes U+FFFD for each invalid byte,
// so two such IDs can become one on the wire.
func TestDerivedIdDecodesBackToItsParts(t *testing.T) {
	t.Parallel()

	random := seededRandom(t)

	for range 2000 {
		resourceType := "T" + randomPart(random)
		parent := "p" + randomPart(random)
		key := make([]plugin.KeyField, random.IntN(4))
		for i := range key {
			key[i] = plugin.KeyField{Name: randomPart(random), Value: randomPart(random)}
		}

		id, err := plugin.DerivedId(resourceType, key, parent)
		if err != nil {
			t.Fatalf("DerivedId(%q, %v, %q): %v", resourceType, key, parent, err)
		}

		gotType, gotKey, gotParent, err := decodeDerivedId(id)
		if err != nil {
			t.Fatalf("decode %q: %v", id, err)
		}
		if gotType != resourceType || gotParent != parent || !slices.Equal(gotKey, key) {
			t.Fatalf("DerivedId(%q, %v, %q) = %q\ndecoded to (%q, %v, %q)",
				resourceType, key, parent, id, gotType, gotKey, gotParent)
		}
	}
}

// seededRandom returns a source of random test input, and logs its seeds so that a
// failure can be run again.
func seededRandom(t *testing.T) *rand.Rand {
	t.Helper()

	seedA := rand.Uint64() //nolint:gosec // test input, not a secret
	seedB := rand.Uint64() //nolint:gosec // test input, not a secret
	t.Logf("seeds: %d, %d", seedA, seedB)
	return rand.New(rand.NewPCG(seedA, seedB)) //nolint:gosec // test input, not a secret
}

// randomPart returns a short string that is rich in the characters the grammar reserves.
func randomPart(random *rand.Rand) string {
	const alphabet = ";=@%:/ aZ9é\"'"
	runes := []rune(alphabet)
	var part strings.Builder
	for range random.IntN(8) {
		part.WriteRune(runes[random.IntN(len(runes))])
	}
	return part.String()
}

// decodeDerivedId splits a derived ID into its type, its key and its parent.
func decodeDerivedId(id string) (resourceType string, key []plugin.KeyField, parent string, err error) {
	rest, found := strings.CutPrefix(id, "disco:")
	if !found {
		return "", nil, "", fmt.Errorf("%q does not start with the reserved prefix", id)
	}
	head, parent, found := strings.Cut(rest, "@")
	if !found {
		return "", nil, "", fmt.Errorf("%q has no parent", id)
	}
	parts := strings.Split(head, ";")
	if resourceType, err = percentDecode(parts[0]); err != nil {
		return "", nil, "", err
	}
	key = make([]plugin.KeyField, 0, len(parts)-1)
	for _, part := range parts[1:] {
		field, err := decodeKeyField(part)
		if err != nil {
			return "", nil, "", err
		}
		key = append(key, field)
	}
	return resourceType, key, parent, nil
}

func decodeKeyField(part string) (plugin.KeyField, error) {
	name, value, found := strings.Cut(part, "=")
	if !found {
		return plugin.KeyField{}, fmt.Errorf("key field %q has no value", part)
	}
	name, err := percentDecode(name)
	if err != nil {
		return plugin.KeyField{}, err
	}
	value, err = percentDecode(value)
	if err != nil {
		return plugin.KeyField{}, err
	}
	return plugin.KeyField{Name: name, Value: value}, nil
}

// percentDecode reverses the encoder's four escapes and accepts no other.
func percentDecode(text string) (string, error) {
	escapes := map[string]string{"%25": "%", "%3B": ";", "%3D": "=", "%40": "@"}
	var decoded strings.Builder
	for len(text) > 0 {
		if text[0] != '%' {
			decoded.WriteByte(text[0])
			text = text[1:]
			continue
		}
		if len(text) < 3 {
			return "", fmt.Errorf("cut-off escape %q", text)
		}
		plain, known := escapes[text[:3]]
		if !known {
			return "", fmt.Errorf("unknown escape %q", text[:3])
		}
		decoded.WriteString(plain)
		text = text[3:]
	}
	return decoded.String(), nil
}

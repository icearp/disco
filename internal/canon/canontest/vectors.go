package canontest

// Vector is one golden vector of the stored form: the properties a provider sent, and
// the text the design gives for them.
type Vector struct {
	Name       string
	Properties string
	Stored     string

	// Escaped says that the input must hold a backslash, so that the vector tests an
	// escape and not the character a tool wrote in its place.
	Escaped bool
}

// StoredVectors returns the golden vectors that have an output: those of "Stored
// form" in the design's section "Canonical form, paths and diffs", rules 2 to 7, and
// of the measurements under "How the stored form is made" that give a text. The
// inputs that the canonical form refuses have none, and are in the tests of canon.
func StoredVectors() []Vector {
	return []Vector{
		{Name: "members sorted by name", Properties: `{"b":1,"a":2,"C":3}`, Stored: `{"C":3,"a":2,"b":1}`},
		{Name: "members sorted at every depth", Properties: `{"z":{"y":1,"x":[{"q":1,"p":2}]}}`, Stored: `{"z":{"x":[{"p":2,"q":1}],"y":1}}`},
		{
			Name:       "names compared as UTF-16 code units, not as UTF-8 bytes",
			Properties: "{\"\ue000\":1,\"\U0001f600\":2}", Stored: "{\"\U0001f600\":2,\"\ue000\":1}",
		},
		{Name: "a null member is kept", Properties: `{"a":null}`, Stored: `{"a":null}`},
		{Name: "empty values are kept", Properties: `{"s":"","l":[],"o":{}}`, Stored: `{"l":[],"o":{},"s":""}`},
		{Name: "minus zero", Properties: `{"n":-0}`, Stored: `{"n":0}`},
		{Name: "the largest 64-bit unsigned integer keeps its digits", Properties: `{"n":18446744073709551615}`, Stored: `{"n":18446744073709551615}`},
		{Name: "a 30-digit integer keeps its digits", Properties: `{"n":-123456789012345678901234567890}`, Stored: `{"n":-123456789012345678901234567890}`},
		{Name: "a fraction is written as a double", Properties: `{"n":1.50,"m":1.0,"k":0.1e1}`, Stored: `{"k":1,"m":1,"n":1.5}`},
		{Name: "an exponent is written as a double", Properties: `{"n":1E2,"m":1e21}`, Stored: `{"m":1e+21,"n":100}`},
		{Name: "beyond a double's range", Properties: `{"n":1e400,"m":-1e400}`, Stored: `{"m":-1.7976931348623157e+308,"n":1.7976931348623157e+308}`},
		{Name: "too small for a double", Properties: `{"n":1e-400,"m":-1e-400}`, Stored: `{"m":0,"n":0}`},
		{Name: "strings are not normalized", Properties: "{\"a\":\"\u00e9\",\"b\":\"e\u0301\",\"c\":\" Mixed Case \"}", Stored: "{\"a\":\"\u00e9\",\"b\":\"e\u0301\",\"c\":\" Mixed Case \"}"},
		{Name: "an escape is rewritten to its shortest form", Properties: `{"a":"\u0041\u00e9\/"}`, Stored: "{\"a\":\"A\u00e9/\"}", Escaped: true},
		{Name: "no whitespace between tokens", Properties: "{ \"a\" : [ 1 ,\n\t2 ] }", Stored: `{"a":[1,2]}`},
		{Name: "a list keeps the provider's order", Properties: `{"l":[3,1,2,{"b":1,"a":2},1]}`, Stored: `{"l":[3,1,2,{"a":2,"b":1},1]}`},
	}
}

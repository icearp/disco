package plugin_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// TestMessageTypesFitProtobuf fails on a value that protobuf cannot carry. It checks
// what the methods of Provider and Session take and return, every exported struct of the
// package, and every type that one of those names. docs/architecture.md, under
// Transports, gives the rule: "Messages use strings, booleans, doubles, 32-bit integers,
// bytes, nested messages, lists and string-to-string maps. There are no 64-bit integers
// and no untyped values." A pointer to a scalar or to a message is accepted as a field
// that may be absent: the design's own Quota.QuotaUsage is a pointer to a double.
func TestMessageTypesFitProtobuf(t *testing.T) {
	t.Parallel()

	declared := declaredTypes(t)

	pending := []string{"Provider", "Session"}
	for _, name := range pending {
		if _, isInterface := declared[name].(*ast.InterfaceType); !isInterface {
			t.Fatalf("the package declares no interface named %s", name)
		}
	}

	structs := 0
	for name, expr := range declared {
		if _, isStruct := expr.(*ast.StructType); isStruct && ast.IsExported(name) {
			pending = append(pending, name)
			structs++
		}
	}
	// A walk that finds no struct would pass whatever the package holds.
	if structs == 0 {
		t.Fatal("found no exported struct in the package")
	}

	visited := map[string]bool{}
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		expr, isDeclared := declared[name]
		if !isDeclared || visited[name] {
			continue
		}
		visited[name] = true
		pending = append(pending, namesIn(expr)...)
		switch typed := expr.(type) {
		case *ast.StructType:
			if reason := unfit(typed, declared); reason != "" {
				t.Errorf("%s: %s", name, reason)
			}
		case *ast.InterfaceType:
			for _, reason := range unfitMethods(typed, declared) {
				t.Errorf("%s.%s", name, reason)
			}
		}
	}
}

// TestShapeCheckOfMethods shows what the check accepts in a method and nowhere else, and
// that it still refuses what protobuf cannot carry.
func TestShapeCheckOfMethods(t *testing.T) {
	t.Parallel()

	declared := map[string]ast.Expr{
		"Message": &ast.StructType{Fields: &ast.FieldList{}},
		"Union":   &ast.InterfaceType{Methods: &ast.FieldList{}},
	}
	cases := []struct {
		source string
		fits   bool
	}{
		{"context.Context", true},
		{"error", true},
		{"Union", true},
		{"iter.Seq2[Union, error]", true},
		{"[]Message", true},
		{"map[string]string", true},
		{"map[string]any", false},
		{"iter.Seq2[int64, error]", false},
		{"iter.Seq[Union]", false},
		{"io.Reader", false},
		{"any", false},
	}

	for _, c := range cases {
		t.Run(c.source, func(t *testing.T) {
			t.Parallel()

			expr, err := parser.ParseExpr(c.source)
			if err != nil {
				t.Fatalf("parse %q: %v", c.source, err)
			}
			reason := unfitInMethod(expr, declared)
			if c.fits && reason != "" {
				t.Errorf("%s was rejected: %s", c.source, reason)
			}
			if !c.fits && reason == "" {
				t.Errorf("%s was accepted", c.source)
			}
		})
	}
}

// TestShapeCheckRejectsWhatProtobufCannotCarry shows that the check used above can fail.
func TestShapeCheckRejectsWhatProtobufCannotCarry(t *testing.T) {
	t.Parallel()

	declared := map[string]ast.Expr{
		"Text":    ast.NewIdent("string"),
		"Count":   ast.NewIdent("int64"),
		"Message": &ast.StructType{Fields: &ast.FieldList{}},
		"Union":   &ast.InterfaceType{Methods: &ast.FieldList{}},
		"Names":   &ast.ArrayType{Elt: ast.NewIdent("string")},
	}
	cases := []struct {
		source string
		fits   bool
	}{
		{"string", true},
		{"bool", true},
		{"float64", true},
		{"int32", true},
		{"uint32", true},
		{"[]byte", true},
		{"json.RawMessage", true},
		{"Message", true},
		{"Text", true},
		{"[]Message", true},
		{"[]string", true},
		{"[][]byte", true},
		{"map[string]string", true},
		{"*float64", true},
		{"*Message", true},
		{"struct{ Name string }", true},
		{"struct{ Count int64 }", false},
		{"struct{ Inner struct{ Value any } }", false},
		{"*Names", false},
		{"*Union", false},
		{"int", false},
		{"int64", false},
		{"uint64", false},
		{"float32", false},
		{"any", false},
		{"interface{}", false},
		{"Count", false},
		{"Union", false},
		{"Unknown", false},
		{"[]int64", false},
		{"[][]string", false},
		{"[]*float64", false},
		{"[]*Message", false},
		{"Names", true},
		{"[]Names", false},
		{"map[string]int32", false},
		{"map[string]any", false},
		{"map[int32]string", false},
		{"*[]string", false},
		{"**float64", false},
		{"*int64", false},
		{"[4]string", false},
		{"time.Time", false},
		{"func()", false},
		{"chan string", false},
	}

	for _, c := range cases {
		t.Run(c.source, func(t *testing.T) {
			t.Parallel()

			expr, err := parser.ParseExpr(c.source)
			if err != nil {
				t.Fatalf("parse %q: %v", c.source, err)
			}
			reason := unfit(expr, declared)
			if c.fits && reason != "" {
				t.Errorf("%s was rejected: %s", c.source, reason)
			}
			if !c.fits && reason == "" {
				t.Errorf("%s was accepted", c.source)
			}
		})
	}
}

// declaredTypes parses the package's own files and returns each declared type by name.
func declaredTypes(t *testing.T) map[string]ast.Expr {
	t.Helper()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("list the package's folder: %v", err)
	}
	declared := map[string]ast.Expr{}
	files := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(files, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		addTypes(declared, file)
	}
	return declared
}

func addTypes(declared map[string]ast.Expr, file *ast.File) {
	for _, declaration := range file.Decls {
		general, isGeneral := declaration.(*ast.GenDecl)
		if !isGeneral || general.Tok != token.TYPE {
			continue
		}
		for _, spec := range general.Specs {
			if typeSpec, isType := spec.(*ast.TypeSpec); isType {
				declared[typeSpec.Name.Name] = typeSpec.Type
			}
		}
	}
}

func fieldNames(field *ast.Field) string {
	names := make([]string, 0, len(field.Names))
	for _, name := range field.Names {
		names = append(names, name.Name)
	}
	return strings.Join(names, ",")
}

// namesIn returns every plain type name a type expression mentions.
func namesIn(expr ast.Expr) []string {
	var names []string
	ast.Inspect(expr, func(node ast.Node) bool {
		if _, isSelector := node.(*ast.SelectorExpr); isSelector {
			return false
		}
		if ident, isIdent := node.(*ast.Ident); isIdent {
			names = append(names, ident.Name)
		}
		return true
	})
	return names
}

// unfitMethods returns one line for each value that a method of an interface takes or
// returns and that protobuf cannot carry.
func unfitMethods(methods *ast.InterfaceType, declared map[string]ast.Expr) []string {
	var reasons []string
	for _, method := range methods.Methods.List {
		for _, value := range valuesOf(method) {
			if reason := unfitInMethod(value, declared); reason != "" {
				reasons = append(reasons, fieldNames(method)+": "+reason)
			}
		}
	}
	return reasons
}

// valuesOf returns the types of what an interface's method takes and returns.
func valuesOf(method *ast.Field) []ast.Expr {
	signature, isMethod := method.Type.(*ast.FuncType)
	if !isMethod {
		return nil
	}
	var values []ast.Expr
	for _, parameter := range signature.Params.List {
		values = append(values, parameter.Type)
	}
	if signature.Results != nil {
		for _, result := range signature.Results.List {
			values = append(values, result.Type)
		}
	}
	return values
}

// unfitInMethod is unfit for a value that a method takes or returns. A method may also
// take a context, return an error, name an interface of the package, and return a stream
// of such values: none of those is a field of a message.
func unfitInMethod(expr ast.Expr, declared map[string]ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		if isIdent(typed.X, "context") && typed.Sel.Name == "Context" {
			return ""
		}
	case *ast.Ident:
		if typed.Name == "error" {
			return ""
		}
		if _, isInterface := declared[typed.Name].(*ast.InterfaceType); isInterface {
			return ""
		}
	case *ast.IndexListExpr:
		stream, isSelector := typed.X.(*ast.SelectorExpr)
		if !isSelector || !isIdent(stream.X, "iter") || stream.Sel.Name != "Seq2" {
			return "the only generic type allowed is iter.Seq2"
		}
		for _, yielded := range typed.Indices {
			if reason := unfitInMethod(yielded, declared); reason != "" {
				return reason
			}
		}
		return ""
	}
	return unfit(expr, declared)
}

// unfit returns why protobuf cannot carry a field of the given type, or "" when it can.
func unfit(expr ast.Expr, declared map[string]ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.Ident:
		return unfitNamed(typed.Name, declared)
	case *ast.ArrayType:
		return unfitList(typed, declared)
	case *ast.MapType:
		if isIdent(typed.Key, "string") && isIdent(typed.Value, "string") {
			return ""
		}
		return "a map must be from string to string"
	case *ast.StarExpr:
		return unfitPointer(typed, declared)
	case *ast.SelectorExpr:
		if isIdent(typed.X, "json") && typed.Sel.Name == "RawMessage" {
			return ""
		}
		return "a type of another package, other than json.RawMessage for bytes"
	case *ast.StructType:
		for _, field := range typed.Fields.List {
			if reason := unfit(field.Type, declared); reason != "" {
				return "field " + fieldNames(field) + ": " + reason
			}
		}
		return ""
	default:
		return "not a string, boolean, double, 32-bit integer, bytes, message, list or string map"
	}
}

// unfitPointer accepts a pointer to a scalar or to a message, by its name.
func unfitPointer(pointer *ast.StarExpr, declared map[string]ast.Expr) string {
	const reason = "a pointer must be to a scalar or to a message"
	target, isName := pointer.X.(*ast.Ident)
	if !isName {
		return reason
	}
	underlying := ast.Expr(target)
	for {
		name, isName := underlying.(*ast.Ident)
		if !isName || declared[name.Name] == nil {
			break
		}
		underlying = declared[name.Name]
	}
	switch underlying.(type) {
	case *ast.Ident, *ast.StructType:
		return unfitNamed(target.Name, declared)
	default:
		return reason
	}
}

func unfitNamed(name string, declared map[string]ast.Expr) string {
	switch name {
	case "string", "bool", "float64", "int32", "uint32":
		return ""
	}
	underlying, found := declared[name]
	if !found {
		return name + " is not a string, boolean, double or 32-bit integer, nor a type the package declares"
	}
	switch underlying.(type) {
	case *ast.InterfaceType:
		return name + " is an interface, which is an untyped value on the wire"
	case *ast.StructType:
		// The walk checks a named message once, under its own name. Checking it again
		// here would not end for a message that holds itself.
		return ""
	default:
		return unfit(underlying, declared)
	}
}

func unfitList(list *ast.ArrayType, declared map[string]ast.Expr) string {
	if list.Len != nil {
		return "an array of fixed length"
	}
	if isIdent(list.Elt, "byte") {
		return ""
	}
	element := list.Elt
	if name, isName := element.(*ast.Ident); isName && declared[name.Name] != nil {
		element = declared[name.Name]
	}
	if _, isPointer := element.(*ast.StarExpr); isPointer {
		return "a list of pointers"
	}
	if inner, nested := element.(*ast.ArrayType); nested {
		if inner.Len == nil && isIdent(inner.Elt, "byte") {
			return ""
		}
		return "a list of lists"
	}
	return unfit(list.Elt, declared)
}

func isIdent(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

func TestSurface(t *testing.T) {
	snapshot := func(body string) string {
		t.Helper()
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, "fixture.go", "package fixture\n"+body, 0)
		if err != nil {
			t.Fatal(err)
		}
		pkg, err := new(types.Config).Check("example.test/fixture", fs, []*ast.File{f}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return surface(pkg)
	}
	base := "type Record[T any] struct { ID int; hidden int }\nfunc (*Record[T]) Run(v T) {}\nconst Code=2\ntype Reader interface{Read() string}"
	want := snapshot(base)
	if strings.Contains(want, "hidden") || !strings.Contains(want, "Run(") {
		t.Fatal(want)
	}
	if got := snapshot(strings.ReplaceAll(base, "hidden int", "private string") + "\nfunc local(){}"); got != want {
		t.Fatalf("private changes leaked: %s", got)
	}
	for _, change := range [][2]string{{"ID int", "ID string"}, {"hidden int", "hidden []int"}, {"Code=2", "Code=3"}, {"Run(v T)", "Run(v int)"}, {"*Record[T]", "Record[T]"}, {"T any", "T comparable"}, {"Read() string", "Read() int"}, {"ID int", "ID int `json:\"id\"`"}} {
		if snapshot(strings.Replace(base, change[0], change[1], 1)) == want {
			t.Fatalf("missed %v", change)
		}
	}
}

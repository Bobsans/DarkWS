// Command apicheck compares the compiled SDK surface with the reviewed snapshot.
// Run from the Go module root. Use -write only after reviewing API changes.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
)

const baseline = "public-api.txt"

func main() {
	write := flag.Bool("write", false, "replace the reviewed API snapshot")
	flag.Parse()
	if err := check(*write); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func check(write bool) error {
	if _, err := os.Stat("go.mod"); err != nil {
		return fmt.Errorf("run apicheck from the Go module root: %w", err)
	}
	text, err := snapshot()
	if err != nil {
		return err
	}
	if write {
		return os.WriteFile(baseline, []byte(text), 0644)
	}
	old, err := os.ReadFile(baseline)
	if err != nil {
		return err
	}
	expected := strings.ReplaceAll(string(old), "\r\n", "\n")
	if expected != text {
		before, after := strings.Split(expected, "\n"), strings.Split(text, "\n")
		for i := range min(len(before), len(after)) {
			if before[i] != after[i] {
				fmt.Fprintf(os.Stderr, "%s:%d\n- %s\n+ %s\n", baseline, i+1, before[i], after[i])
				break
			}
		}
		return fmt.Errorf("Go API changed. Review compatibility, then run go run ./internal/apicheck -write and inspect the diff")
	}
	fmt.Println("Go public API matches", baseline)
	return nil
}

func snapshot() (string, error) {
	cmd := exec.Command("go", "list", "-deps", "-export", "-json=Name,ImportPath,Export,DepOnly", "./...")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	files := map[string]string{}
	var names []string
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p struct {
			Name, ImportPath, Export string
			DepOnly                  bool
		}
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}
		files[p.ImportPath] = p.Export
		if !p.DepOnly && p.Name != "main" && !strings.Contains("/"+p.ImportPath+"/", "/internal/") {
			names = append(names, p.ImportPath)
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no public Go packages found")
	}
	imp := importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(files[path])
	})
	slices.Sort(names)
	var outText strings.Builder
	for _, path := range names {
		pkg, err := imp.Import(path)
		if err != nil {
			return "", fmt.Errorf("inspect %s: %w", path, err)
		}
		outText.WriteString(surface(pkg))
	}
	return outText.String(), nil
}

func surface(pkg *types.Package) string {
	q := func(p *types.Package) string {
		if p == pkg {
			return ""
		}
		return p.Path()
	}
	var lines []string
	for _, name := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(name)
		if !obj.Exported() {
			continue
		}
		decl := types.ObjectString(obj, q)
		if c, ok := obj.(*types.Const); ok {
			decl += " = " + c.Val().ExactString()
		}
		if tn, ok := obj.(*types.TypeName); ok && !tn.IsAlias() {
			named := tn.Type().(*types.Named)
			if st, ok := named.Underlying().(*types.Struct); ok {
				// Field order, tags, keyed-literal restrictions and comparability affect callers.
				var fields []*types.Var
				var tags []string
				for i := range st.NumFields() {
					if field := st.Field(i); field.Exported() {
						fields = append(fields, field)
						tags = append(tags, st.Tag(i))
					}
				}
				prefix := strings.TrimSuffix(decl, types.TypeString(st, q))
				decl = prefix + types.TypeString(types.NewStruct(fields, tags), q)
				if len(fields) != st.NumFields() {
					decl += " [private fields]"
				}
				if types.Comparable(named) {
					decl += " [comparable]"
				}
			}
			for i := range named.NumMethods() {
				if m := named.Method(i); m.Exported() {
					lines = append(lines, types.ObjectString(m, q))
				}
			}
		}
		lines = append(lines, decl)
	}
	slices.Sort(lines)
	return "package " + pkg.Path() + " (" + pkg.Name() + ")\n" + strings.Join(lines, "\n") + "\n\n"
}

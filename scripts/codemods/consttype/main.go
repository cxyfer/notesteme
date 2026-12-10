// consttype 是 Go AST codemod：將指定檔案中符合前綴的未具名 const 宣告升級為具名型別，
// 只修改語法樹上的 ValueSpec.Type，不觸碰註解、字串常值或其他宣告。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"strings"
)

func rewrite(filename string, src []byte, prefix, typeName string) ([]byte, int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, 0, err
	}

	changed := 0
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || vs.Type != nil || len(vs.Names) == 0 {
				continue
			}
			allMatch := true
			for _, name := range vs.Names {
				if !strings.HasPrefix(name.Name, prefix) {
					allMatch = false
					break
				}
			}
			if allMatch {
				vs.Type = ast.NewIdent(typeName)
				changed++
			}
		}
	}

	var buf bytes.Buffer
	if err := format.Node(&buf, fset, f); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), changed, nil
}

func main() {
	file := flag.String("file", "", "目標 .go 檔案路徑")
	prefix := flag.String("prefix", "", "要套用型別的常數名稱前綴（例如 Outcome）")
	typeName := flag.String("type", "", "具名列舉型別名稱（例如 Outcome）")
	write := flag.Bool("write", false, "直接寫回檔案（未指定時輸出至 stdout）")
	flag.Parse()

	if *file == "" || *prefix == "" || *typeName == "" {
		fmt.Fprintln(os.Stderr, "用法：consttype -file <path.go> -prefix <Prefix> -type <TypeName> [-write]")
		os.Exit(2)
	}

	raw, err := os.ReadFile(*file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "讀取失敗：%v\n", err)
		os.Exit(1)
	}
	out, changed, err := rewrite(*file, raw, *prefix, *typeName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "改寫失敗：%v\n", err)
		os.Exit(1)
	}
	if *write {
		if err := os.WriteFile(*file, out, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "寫入失敗：%v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "%s：已為 %d 個 const 宣告加上型別 %s\n", *file, changed, *typeName)
		return
	}
	_, _ = os.Stdout.Write(out)
}

package db

import (
	"io/fs"
	"os"
	"strings"
	"testing"
)

// sqlc 有时不认某些写法里的 sqlc.arg（例如 NOT (...) 里），原样留在生成的 SQL 里，运行时才报错。
func TestNoUnparsedSQLCMacros(t *testing.T) {
	dir := os.DirFS(".")
	files, err := fs.Glob(dir, "*.sql.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v %v", files, err)
	}
	for _, f := range files {
		b, err := fs.ReadFile(dir, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range []string{"sqlc.arg(", "sqlc.narg(", "sqlc.slice("} {
			if strings.Contains(string(b), m) {
				t.Errorf("%s 里还有 %s：改写那条查询", f, m)
			}
		}
	}
}

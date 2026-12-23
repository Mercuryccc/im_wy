package audit

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 代码里写操作日志用的动作名都登记过，名字合规。
func TestActionsRegistered(t *testing.T) {
	name := regexp.MustCompile(`^[a-z]+(\.[a-z0-9_]+){1,2}$`)
	for _, a := range Actions() {
		if !name.MatchString(a.Action) || a.Label == "" || a.Module == "" {
			t.Errorf("登记的动作不合规：%+v", a)
		}
	}
	use := regexp.MustCompile(`(?:[aA]ction(?:, \w+)?\s*[:=]+\s*|[rR]ecord\w*\((?:ctx, (?:a, )?)?|audit[A-Z]\w+\s*=\s*)"([^"]+\.[^"]+)"`)
	seen := 0
	for _, dir := range []string{"../", "../../cmd"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(filepath.ToSlash(path), "/stub/") {
				return err
			}
			src, err := os.ReadFile(path) //nolint:gosec // 只读本仓库的源码
			for _, m := range use.FindAllStringSubmatch(string(src), -1) {
				seen++
				if _, ok := labels[m[1]]; !ok {
					t.Errorf("%s 用了没有登记的动作 %s", path, m[1])
				}
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 70 {
		t.Errorf("只找到 %d 处动作名，正则可能过时了", seen)
	}
}

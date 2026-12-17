package migrations

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// 文件名格式见 README.md：<6 位序号>_<英文短名>.up.sql
var upFile = regexp.MustCompile(`^(\d{6})_[a-z0-9]+(?:_[a-z0-9]+)*\.up\.sql$`)

// 两人各自在分支上加迁移时，可能取到同一个序号；文件名不同，git 不会报冲突，
// golang-migrate 却会在运行时因重复版本拒绝启动。这里在 CI 里提前拦住。
func TestMigrationFiles(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读取迁移目录失败: %v", err)
	}

	seen := make(map[string]string) // 序号 -> 文件名
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		if strings.HasSuffix(name, ".down.sql") {
			t.Errorf("%s：迁移只向前，不写 .down.sql，出错时再加一个新迁移修正", name)
			continue
		}
		m := upFile.FindStringSubmatch(name)
		if m == nil {
			t.Errorf("%s：文件名应为 <6 位序号>_<英文短名>.up.sql，例如 000001_create_users.up.sql", name)
			continue
		}
		if prev, dup := seen[m[1]]; dup {
			t.Errorf("序号 %s 重复：%s 和 %s；请 rebase main，后合并的一方改用下一个未用序号", m[1], prev, name)
			continue
		}
		seen[m[1]] = name
	}
}

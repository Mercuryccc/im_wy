package audit

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// anchor 是 anchors.log 的一行（JSON）：某个时刻链上一条日志的 ID 和 hash。文件在数据目录里，随每日备份带走，
// 只改数据库的人改不到它，所以整段重算哈希也查得出来。
type anchor struct {
	At    time.Time `json:"at"`
	LogID int64     `json:"log_id"`
	Hash  string    `json:"hash"`
	// Pruned 为 true 时是清理记录：ID 不大于 LogID 的日志已按保留期删除，校验从下一条接上。
	Pruned bool `json:"pruned,omitempty"`
}

// anchorFile 是锚点文件的路径：<数据目录>/audit/anchors.log。
type anchorFile string

func anchorsIn(dataDir string) anchorFile {
	return anchorFile(filepath.Join(dataDir, "audit", "anchors.log"))
}

// load 读出全部锚点，从旧到新；文件还没有时返回空。有一行读不懂就报错：锚点被动过，不能当没有。
func (f anchorFile) load() ([]anchor, error) {
	file, err := os.Open(string(f))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("读锚点文件：%w", err)
	}
	defer func() { _ = file.Close() }()
	var out []anchor
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		var a anchor
		if err := json.Unmarshal(sc.Bytes(), &a); err != nil || a.LogID < 1 || len(a.Hash) != len(zeroHash) {
			return nil, fmt.Errorf("锚点文件 %s 第 %d 行不对", f, len(out)+1)
		}
		out = append(out, a)
	}
	if err := sc.Err(); err != nil { // 不返回读到一半的
		return nil, fmt.Errorf("读锚点文件：%w", err)
	}
	return out, nil
}

// add 在文件末尾加一行，落盘后才返回。
func (f anchorFile) add(a anchor) error {
	line, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(string(f)), 0o700); err != nil {
		return fmt.Errorf("建锚点目录：%w", err)
	}
	file, err := os.OpenFile(string(f), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("写锚点文件：%w", err)
	}
	_, err = file.Write(append(line, '\n'))
	return errors.Join(err, file.Sync(), file.Close())
}

// split 分出清理到的位置（没清理过为零值）和它之后的锚点。
func split(all []anchor) (pruned anchor, rest []anchor) {
	for _, a := range all {
		if a.Pruned && a.LogID > pruned.LogID {
			pruned = a
		}
	}
	for _, a := range all {
		if !a.Pruned && a.LogID > pruned.LogID {
			rest = append(rest, a)
		}
	}
	return pruned, rest
}

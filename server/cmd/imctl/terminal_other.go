//go:build !windows

package main

import "os"

// isTerminal 报告 f 是不是终端。空设备也是字符设备，要另外排除，否则密码换掉了却没有人看到。
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err == nil && !os.SameFile(st, null)
}

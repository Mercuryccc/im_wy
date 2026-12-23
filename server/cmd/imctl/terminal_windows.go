package main

import (
	"os"
	"syscall"
)

// isTerminal 报告 f 是不是控制台。Windows 上 os.SameFile 分不清控制台和空设备，要问系统。
func isTerminal(f *os.File) bool {
	var mode uint32
	return syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode) == nil
}

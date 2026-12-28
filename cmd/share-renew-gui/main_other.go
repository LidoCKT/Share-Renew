//go:build !windows && !darwin

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "Share-Renew GUI 目前提供 Windows (win-x64) 与 macOS 版本。Linux 请使用 CLI 工具 share-renew。")
	os.Exit(1)
}

//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// Headless version for testing on Linux/macOS: prints the pairing code.
func main() {
	home, _ := os.UserHomeDir()
	a := &App{cfgPath: filepath.Join(home, ".config", "nuvuvr", "pc-helper.json")}
	if p := os.Getenv("NUVU_CFG"); p != "" {
		a.cfgPath = p
	}
	a.load()
	for _, f := range os.Args[1:] {
		a.addFolder(f)
	}
	a.showCode = func(c string) { fmt.Println("CODE", c) }
	if err := a.serve(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println("serving", a.cfg.Folders)
	select {}
}

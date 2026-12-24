//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
)

func steamRoots() []string        { return nil }
func savedGames() string          { return "" }
func gameRunning() bool           { return os.Getenv("SKYSTAT_RUNNING") != "" } // for testing
func openFolder(dir string) error { return exec.Command("xdg-open", dir).Start() }
func isLocked(err error) bool     { return false }
func alert(msg string)            { fmt.Println(msg) }

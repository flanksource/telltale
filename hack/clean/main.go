package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	if err := clean(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func clean() error {
	if err := os.RemoveAll(".bin"); err != nil {
		return err
	}
	for _, directory := range []string{"webapp/dist", "webapp/hubpage/dist"} {
		entries, err := os.ReadDir(directory)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Name() == ".gitkeep" {
				continue
			}
			if err := os.RemoveAll(filepath.Join(directory, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

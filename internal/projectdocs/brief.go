// Package projectdocs exposes one operator-published document to Discord.
package projectdocs

import (
	_ "embed"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

//go:embed demo.md
var demo string

// Read returns the published brief. Discord supplies no path or command.
func Read() (string, error) {
	return read("/etc/eris/project-discord.md")
}

func read(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return demo, nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("invalid project brief")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	const limit = 8000
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if len(data) > limit || !utf8.Valid(data) || strings.TrimSpace(string(data)) == "" {
		return "", errors.New("invalid project brief")
	}
	return string(data), nil
}

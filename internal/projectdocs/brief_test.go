package projectdocs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishedBrief(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brief.md")
	if got, err := read(path); err != nil || !strings.Contains(got, "signaletique.gd") {
		t.Fatal("missing demo evidence", err)
	}
	for _, content := range []string{"published evidence", "", strings.Repeat("x", 8001)} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := read(path)
		if content == "published evidence" {
			if err != nil || got != content {
				t.Fatal("published evidence not read", err)
			}
		} else if err == nil {
			t.Fatal("invalid brief accepted")
		}
	}
	link := path + ".link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := read(link); err == nil {
		t.Fatal("symlink accepted")
	}
}

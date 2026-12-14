package writefile

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/thejaykobe/k3os/pkg/config"
)

func TestUnchanged(t *testing.T) {
	root := t.TempDir()
	f := &config.File{Path: "/var/lib/connman/default.config", Content: "[service_eth0]\nType=ethernet\n"}
	p := filepath.Join(root, f.Path)

	if _, same := Unchanged(f, root); same {
		t.Fatal("missing file reported unchanged")
	}
	if _, err := WriteFile(f, root); err != nil {
		t.Fatal(err)
	}
	if _, same := Unchanged(f, root); !same {
		t.Fatal("file just written reported changed")
	}

	own := fmt.Sprintf("%d:%d", os.Geteuid(), os.Getegid())
	cases := []struct {
		name string
		edit func(f config.File) config.File
		same bool
	}{
		{"same owner by id", func(f config.File) config.File { f.Owner = own; return f }, true},
		{"different content", func(f config.File) config.File { f.Content += "IPv6=off\n"; return f }, false},
		{"same length, different content", func(f config.File) config.File { f.Content = "[service_eth1]\nType=ethernet\n"; return f }, false},
		{"different permissions", func(f config.File) config.File { f.RawFilePermissions = "0600"; return f }, false},
		{"setuid is never compared", func(f config.File) config.File { f.RawFilePermissions = "4644"; return f }, false},
		{"unknown owner", func(f config.File) config.File { f.Owner = "no-such-user-k3os"; return f }, false},
		{"different owner", func(f config.File) config.File { f.Owner = fmt.Sprintf("%d", os.Geteuid()+4242); return f }, false},
		{"encoded content", func(f config.File) config.File { f.Encoding = "b64"; return f }, false},
	}
	for _, c := range cases {
		g := c.edit(*f)
		if _, same := Unchanged(&g, root); same != c.same {
			t.Errorf("%s: unchanged=%v, want %v", c.name, same, c.same)
		}
	}

	// A symlink to an identical file is still replaced, as before.
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte(f.Content), 0644); err != nil {
		t.Fatal(err)
	}
	os.Remove(p)
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	if _, same := Unchanged(f, root); same {
		t.Error("symlink reported unchanged")
	}
}

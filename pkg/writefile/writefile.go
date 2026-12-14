package writefile

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path"
	"strconv"
	"strings"
	"syscall"

	"github.com/thejaykobe/k3os/pkg/config"
	"github.com/thejaykobe/k3os/pkg/util"
	"github.com/sirupsen/logrus"
)

func WriteFiles(cfg *config.CloudConfig) {
	for i, f := range cfg.WriteFiles {
		c, err := util.DecodeContent(f.Content, f.Encoding)
		if err != nil {
			logrus.Errorf("failed to decode content from write_files item [%d]: %v", i, err)
			continue
		}
		f.Content = string(c)
		f.Encoding = ""
		if p, same := Unchanged(&f, "/"); same {
			logrus.Infof("file %s is unchanged, not rewriting it", p)
			continue
		}
		p, err := WriteFile(&f, "/")
		if err != nil {
			logrus.WithFields(logrus.Fields{"err": err, "path": p}).Errorln("failed to write file")
			continue
		}
		logrus.Infof("wrote file %s to filesystem", p)
	}
}

func WriteFile(f *config.File, root string) (string, error) {
	if f.Encoding != "" {
		return "", fmt.Errorf("unable to write file with encoding %s", f.Encoding)
	}
	p := path.Join(root, f.Path)
	d := path.Dir(p)
	logrus.Infof("writing file to %q", d)
	if err := util.EnsureDirectoryExists(d); err != nil {
		return "", err
	}
	perm, err := f.Permissions()
	if err != nil {
		return "", err
	}
	var tmp *os.File
	// create a temporary file in the same directory to ensure it's on the same filesystem
	if tmp, err = os.CreateTemp(d, "wfs-temp"); err != nil {
		return "", err
	}
	if err := os.WriteFile(tmp.Name(), []byte(f.Content), perm); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	// ensure the permissions are as requested (since WriteFile can be affected by sticky bit)
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return "", err
	}
	if f.Owner != "" {
		// we shell out since we don't have a way to look up unix groups natively
		cmd := exec.Command("chown", f.Owner, tmp.Name())
		if err := cmd.Run(); err != nil {
			return "", err
		}
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return "", err
	}
	return p, nil
}

// Unchanged reports whether f is already on disk with the same content,
// permissions and owner, so WriteFiles can leave it alone. Rewriting an
// identical file still replaces it, and services that watch their config
// react to that: connman, for one, drops and re-applies a provisioned
// network service when /var/lib/connman/*.config is replaced, so every
// `k3os config` briefly took the node's address away. Anything that cannot
// be compared exactly counts as changed and is written as before.
func Unchanged(f *config.File, root string) (string, bool) {
	p := path.Join(root, f.Path)
	if f.Encoding != "" {
		return p, false
	}
	perm, err := f.Permissions()
	if err != nil || perm&^os.ModePerm != 0 {
		// setuid/setgid/sticky are not compared; write to be safe.
		return p, false
	}
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != perm.Perm() ||
		st.Size() != int64(len(f.Content)) {
		return p, false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return p, false
	}
	uid, gid, ok := wantOwner(f.Owner)
	if !ok || int(sys.Uid) != uid || int(sys.Gid) != gid {
		return p, false
	}
	b, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(b, []byte(f.Content)) {
		return p, false
	}
	return p, true
}

// wantOwner resolves the uid and gid WriteFile leaves on a file: the
// writer's own with no owner set, otherwise what `chown OWNER` gives
// ("user", "user:group", "user.group", "uid:gid"; a bare user keeps the
// writer's group).
func wantOwner(owner string) (int, int, bool) {
	uid, gid := os.Geteuid(), os.Getegid()
	if owner == "" {
		return uid, gid, true
	}
	u, g := owner, ""
	if i := strings.IndexAny(owner, ":."); i >= 0 {
		u, g = owner[:i], owner[i+1:]
	}
	if u != "" {
		id, ok := lookupID(u, func(n string) (string, error) {
			usr, err := user.Lookup(n)
			if err != nil {
				return "", err
			}
			return usr.Uid, nil
		})
		if !ok {
			return 0, 0, false
		}
		uid = id
	}
	if g != "" {
		id, ok := lookupID(g, func(n string) (string, error) {
			grp, err := user.LookupGroup(n)
			if err != nil {
				return "", err
			}
			return grp.Gid, nil
		})
		if !ok {
			return 0, 0, false
		}
		gid = id
	}
	return uid, gid, true
}

func lookupID(name string, lookup func(string) (string, error)) (int, bool) {
	if id, err := strconv.Atoi(name); err == nil {
		return id, true
	}
	s, err := lookup(name)
	if err != nil {
		return 0, false
	}
	id, err := strconv.Atoi(s)
	return id, err == nil
}

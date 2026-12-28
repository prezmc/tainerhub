package wire

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Links in the stack's folder are followed as the host would: the rules
// hold for where they lead.
func TestRestrictedLinks(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "demo")
	for _, d := range []string{"conf", "data/sub", "releases/2", "../demo2"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"inside": "conf", "chain": "inside", "missing": "not-yet", "abs": filepath.Join(dir, "conf"), "updown": "data/../conf",
		"rel/current": "../releases/2",
		"out":         "/", "gone": "/not/on/this/host", "up": "../demo2", "sibling": dir + "2", "viaout": "out/etc", "absup": dir + "/../demo2",
		"loop":   "loop",
		"envl":   ".env",
		"whole":  ".",
		"todata": "data/sub", "data/planted": "../conf",
		"Dockerfile.out": "/etc/passwd",
	} {
		p := filepath.Join(dir, link)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	const outside = "leads outside the stack's folder"
	bind := func(src, ro string) string {
		return `{"type":"bind","source":"DIR/` + src + `","target":"/x","read_only":` + ro + `}`
	}
	mounts := func(ms ...string) string {
		return `{"services":{"a":{"image":"x","volumes":[` + strings.Join(ms, ",") + `]}}}`
	}
	cases := map[string]struct {
		json string
		opt  RestrictedOptions
		want string // "" for allowed
	}{
		"plain":              {mounts(bind("conf", "true"), bind("data", "false")), RestrictedOptions{}, ""},
		"not there yet":      {mounts(bind("new/folder", "false")), RestrictedOptions{}, ""},
		"inside":             {mounts(bind("inside", "true")), RestrictedOptions{}, ""},
		"inside, writable":   {mounts(bind("inside", "false")), RestrictedOptions{}, ""},
		"chain":              {mounts(bind("chain", "true")), RestrictedOptions{}, ""},
		"missing inside":     {mounts(bind("missing", "true")), RestrictedOptions{}, ""},
		"absolute inside":    {mounts(bind("abs", "true")), RestrictedOptions{}, ""},
		"dotdot inside":      {mounts(bind("updown", "true")), RestrictedOptions{}, ""},
		"relative parent":    {mounts(bind("rel/current", "true")), RestrictedOptions{}, ""},
		"out":                {mounts(bind("out", "true")), RestrictedOptions{}, outside},
		"through out":        {mounts(bind("out/etc", "true")), RestrictedOptions{}, outside},
		"dangling out":       {mounts(bind("gone", "true")), RestrictedOptions{}, outside},
		"up":                 {mounts(bind("up", "true")), RestrictedOptions{}, outside},
		"sibling prefix":     {mounts(bind("sibling", "true")), RestrictedOptions{}, outside},
		"via another":        {mounts(bind("viaout", "true")), RestrictedOptions{}, outside},
		"absolute then up":   {mounts(bind("absup", "true")), RestrictedOptions{}, outside},
		"loop":               {mounts(bind("loop", "true")), RestrictedOptions{}, "too many symbolic links"},
		"to .env, writable":  {mounts(bind("envl", "false")), RestrictedOptions{}, "TainerHub's own file"},
		"to all, writable":   {mounts(bind("whole", "false")), RestrictedOptions{}, "whole stack folder"},
		"into writable":      {mounts(bind("data", "false"), bind("todata", "true")), RestrictedOptions{}, "./data/sub is inside ./data"},
		"link in writable":   {mounts(bind("data", "false"), bind("data/planted", "true")), RestrictedOptions{}, "./data/planted is inside ./data"},
		"writable via link":  {mounts(bind("todata", "false")), RestrictedOptions{StackFiles: []string{"data/sub/f"}}, "stack file ./data/sub/f is inside ./data/sub"},
		"container via link": {mounts(bind("conf/x", "true")), RestrictedOptions{Writable: map[string]string{"DIR/inside": "old (stopped)"}}, "container old (stopped) can write"},
		"secret":             {`{"secrets":{"s":{"name":"demo_s","file":"DIR/gone"}}}`, RestrictedOptions{}, outside},
		"secret inside":      {`{"secrets":{"s":{"name":"demo_s","file":"DIR/inside/f"}}}`, RestrictedOptions{}, ""},
		"label_file":         {`{"services":{"a":{"image":"x","label_file":["DIR/gone"]}}}`, RestrictedOptions{}, outside},
		"dockerfile":         {`{"services":{"a":{"build":{"context":"DIR","dockerfile":"Dockerfile.out"}}}}`, RestrictedOptions{}, outside},
		"context inside":     {`{"services":{"a":{"build":{"context":"DIR/inside"}}}}`, RestrictedOptions{}, ""},
		"read by compose":    {`{}`, RestrictedOptions{Reads: []string{"gone/.env"}}, outside},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			w := map[string]string{}
			for k, v := range tc.opt.Writable {
				w[strings.ReplaceAll(k, "DIR", dir)] = v
			}
			tc.opt.Writable, tc.opt.Lstat, tc.opt.Readlink = w, os.Lstat, os.Readlink
			p := CheckRestricted([]byte(strings.ReplaceAll(tc.json, "DIR", dir)), "demo", dir, tc.opt)
			if got := strings.Join(p, "; "); (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("problems %q, want %q", got, tc.want)
			}
		})
	}
	if p := CheckRestricted([]byte(strings.ReplaceAll(mounts(bind("conf", "true")), "DIR", dir+"3")), "demo3", dir+"3", RestrictedOptions{Lstat: os.Lstat, Readlink: os.Readlink}); len(p) != 0 {
		t.Errorf("no folder yet: %v", p)
	}
}

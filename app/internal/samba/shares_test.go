package samba

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShareChangePreservesExistingFiles(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "smb.conf")
	index := filepath.Join(dir, "shares.conf")
	file := filepath.Join(dir, "demo.conf")
	write := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(conf, "[global]\n; include = "+index+"\n")
	if CheckSmbConfIncludesIndex(conf, index) == nil {
		t.Fatal("comment is not an include")
	}
	write(conf, "[global]\ninclude = "+index+"\n")
	write(filepath.Join(dir, "testparm"), "#!/bin/sh\nprintf '[global]\\n'\n")
	reload := filepath.Join(dir, "smbcontrol")
	write(reload, "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	options := CreateShareOptions{Path: dir, Browseable: true}
	if err := ApplyShareChange(conf, dir, index, "demo", "create", options); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"demo", "DEMO", "shares"} {
		if err := ApplyShareChange(conf, dir, index, name, "create", options); err == nil {
			t.Fatalf("accepted existing or reserved share %s", name)
		}
	}
	write(reload, "#!/bin/sh\nexit 1\n")
	if err := ApplyShareChange(conf, dir, index, "demo", "delete", options); err == nil {
		t.Fatal("expected reload failure")
	}
	after, err := os.ReadFile(index)
	if err != nil || string(after) != string(before) {
		t.Fatalf("index not restored: %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("snippet not restored: %v", err)
	}
}

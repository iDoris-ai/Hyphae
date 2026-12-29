package dataroot

import (
	"path/filepath"
	"testing"
)

func TestDirDefaultAndOverride(t *testing.T) {
	t.Cleanup(Reset)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got, err := Dir(); err != nil || got != filepath.Join(home, DirName) {
		t.Fatalf("default Dir() = %q, %v", got, err)
	}
	for _, bad := range []string{"", "rel", "./rel", "../rel"} {
		if err := Set(bad); err == nil {
			t.Fatalf("Set(%q) accepted a relative path", bad)
		}
	}
	data := filepath.Join(t.TempDir(), "a", "b")
	if err := Set(data + "/./"); err != nil {
		t.Fatal(err)
	}
	if got, err := Dir(); err != nil || got != data {
		t.Fatalf("override Dir() = %q, %v", got, err)
	}
	t.Setenv("HOME", "")
	if got, err := Dir(); err != nil || got != data {
		t.Fatalf("override must not need HOME: %q, %v", got, err)
	}
	Reset()
	if _, err := Dir(); err == nil {
		t.Fatal("default Dir() with empty HOME must fail")
	}
}

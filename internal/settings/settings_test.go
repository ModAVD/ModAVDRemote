package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSettings(t *testing.T) {
	t.Setenv("LOCALAPPDATA", "")
	if _, err := UserDir(); err == nil {
		t.Fatal("a folder without a place")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	d, err := UserDir()
	if err != nil {
		t.Fatal(err)
	}
	s, err := d.Load()
	if err != nil || s != (Settings{Name: DefaultName}) {
		t.Fatal(s, err)
	}
	want := Settings{Name: "my-pc", Ready: true, Public: true}
	if err := d.Save(want); err != nil {
		t.Fatal(err)
	}
	if s, err = d.Load(); err != nil || s != want {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"{", `{"name":"A B"}`, `{"name":"","ready":true}`} {
		os.WriteFile(filepath.Join(string(d), "settings.json"), []byte(bad), 0o600)
		if _, err := d.Load(); err == nil {
			t.Errorf("%s is taken", bad)
		}
	}
	os.MkdirAll(d.Node(), 0o700)
	os.WriteFile(filepath.Join(d.Node(), "tailscaled.state"), nil, 0o600)
	if err := d.Forget(); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(string(d)); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
}

func TestLock(t *testing.T) {
	d := Dir(filepath.Join(t.TempDir(), "x"))
	unlock, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Lock(); !errors.Is(err, ErrInUse) {
		t.Fatal(err)
	}
	unlock()
	if unlock, err = d.Lock(); err != nil {
		t.Fatal(err)
	}
	unlock()
	if left, _ := os.ReadDir(string(d)); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
}

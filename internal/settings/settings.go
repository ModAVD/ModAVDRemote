// Package settings is what the module remembers, in the folder of the Windows user: %LOCALAPPDATA%\ModAVDRemote.
package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// Settings of the module. The key of the device is not here but in Node().
type Settings struct {
	Name   string `json:"name"`   // of the device in the user's network
	Ready  bool   `json:"ready"`  // the user has signed in
	Public bool   `json:"public"` // the internet is allowed; the manager has to allow it as well
}

// DefaultName says nothing about the computer: with Funnel the name is in the public log of certificates.
const DefaultName = "modavd"

var nameForm = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`)

// ValidName is a name a device may have.
func ValidName(name string) bool { return nameForm.MatchString(name) }

// Dir is the folder with everything the module keeps.
type Dir string

// UserDir is the folder of the Windows user.
func UserDir() (Dir, error) {
	base := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(base) {
		return "", errors.New("LOCALAPPDATA is not set")
	}
	return Dir(filepath.Join(base, "ModAVDRemote")), nil
}

func (d Dir) file() string { return filepath.Join(string(d), "settings.json") }

// Node is the folder of the device: its key, its certificates.
func (d Dir) Node() string { return filepath.Join(string(d), "node") }

// Load reads the settings; a file that cannot be read is an error, not a reason to begin anew.
func (d Dir) Load() (Settings, error) {
	s := Settings{Name: DefaultName}
	data, err := os.ReadFile(d.file())
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	if !ValidName(s.Name) {
		return s, errors.New("the device name in settings.json is not valid")
	}
	return s, nil
}

// Save writes the settings.
func (d Dir) Save(s Settings) error {
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := d.file() + ".new"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.file())
}

// Forget deletes the device's folder and everything that was set.
func (d Dir) Forget() error { return errors.Join(os.RemoveAll(d.Node()), os.Remove(d.file())) }

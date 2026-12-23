package app

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// ErrConfig is the error for a config file that disco cannot take its settings from.
var ErrConfig = errors.New("the config file is wrong")

// pluginSection is the one section of a config file.
const pluginSection = "plugins"

// known returns the settings of a section, or with no section those at the top of the
// file.
func known(section string) []knownSetting {
	if section == pluginSection {
		return []knownSetting{{"allow-unverified", "allow-unverified-plugins", true}}
	}
	return []knownSetting{
		{"db", "db", false},
		{"output", "output", false},
		{"csv-raw", "csv-raw", true},
		{"quiet", "quiet", true},
		{"log-level", "log-level", false},
		{"log-format", "log-format", false},
	}
}

type knownSetting struct {
	name, flag string

	// isSwitch says that the setting takes true or false, and not a text.
	isSwitch bool
}

// Setting is a setting of a config file.
type Setting struct {
	// Name is the setting's name in the file.
	Name string

	// Flag is the name of the flag that it gives a value.
	Flag string

	// Value is the value as the flag would be given it.
	Value string

	// Place is the line of the file it is on, as in "line 3: ".
	Place string
}

// ReadConfig returns the settings of the config file at a path. An empty path is that of
// the user's own config file, which need not be there. from is the file's path, to print.
func ReadConfig(path string) (settings []Setting, from string, err error) {
	named := path != ""
	if !named {
		// With no folder for it, there is no file either.
		if path = configPath(); path == "" {
			return nil, "", nil
		}
	}
	from = Printable(path)
	text, err := os.ReadFile(path) //nolint:gosec // the user's own choice of file
	if errors.Is(err, fs.ErrNotExist) {
		if !named && !hasBrokenLink(path) {
			return nil, from, nil
		}
		return nil, from, fmt.Errorf("%w: there is no file at %s, or a link in that path leads nowhere; make it, or name another with --config", ErrConfig, from)
	}
	if err != nil {
		return nil, from, fmt.Errorf("%w: %s", ErrConfig, Printable(err.Error()))
	}
	settings, err = settingsOf(text)
	if err != nil {
		return nil, from, fmt.Errorf("%w: %s, %w", ErrConfig, from, err)
	}
	return settings, from, nil
}

// hasBrokenLink reports whether a path that leads to no file has a link in it whose target
// is gone. Such a file was there once, so its settings are missed and not left out.
func hasBrokenLink(path string) bool {
	for {
		if _, err := os.Lstat(path); err == nil {
			_, err = os.Stat(path)
			return err != nil
		}
		above := filepath.Dir(path)
		if above == path {
			return false
		}
		path = above
	}
}

// configPath returns the path of the user's own config file: disco/config.toml in
// $XDG_CONFIG_HOME, or in ~/.config where that is not an absolute path. It is empty where
// the user has no home folder either.
func configPath() string {
	folder := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(folder) {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		folder = filepath.Join(home, ".config")
	}
	return filepath.Join(folder, "disco", "config.toml")
}

// settingsOf returns the settings in the text of a config file. It compares the names
// itself: the library takes Quiet for quiet when it fills a struct, and of two settings
// that differ in their letter case the last would count.
func settingsOf(text []byte) ([]Setting, error) {
	var file map[string]any
	if err := toml.Unmarshal(text, &file); err != nil {
		// The library's text can have a setting's name in it, as the file has it.
		text := Printable(err.Error())
		if wrong, is := errors.AsType[*toml.DecodeError](err); is {
			line, _ := wrong.Position()
			text = fmt.Sprintf("line %d: %s", line, text)
		}
		return nil, errors.New(text)
	}
	plugins, isThere := file[pluginSection]
	delete(file, pluginSection)
	settings, err := settingsIn(file, "", text)
	if err != nil || !isThere {
		return settings, err
	}
	section, is := plugins.(map[string]any)
	if !is {
		return nil, fmt.Errorf("%splugins is a section, as in [plugins], and not a setting", placeOf(text, pluginSection))
	}
	more, err := settingsIn(section, pluginSection, text)
	return append(settings, more...), err
}

// settingsIn returns the settings of a section with the values, by name, that a text has
// there. It takes from values what it knows.
func settingsIn(values map[string]any, section string, text []byte) ([]Setting, error) {
	key := func(name string) []string {
		if section == "" {
			return []string{name}
		}
		return []string{section, name}
	}
	var settings []Setting
	for _, one := range known(section) {
		value, given := values[one.name]
		delete(values, one.name)
		_, isText := value.(string)
		_, isBool := value.(bool)
		name := strings.Join(key(one.name), ".")
		switch {
		case !given:
			continue
		case one.isSwitch && !isBool:
			return nil, fmt.Errorf("%sthe setting %s takes true or false, without quotes", placeOf(text, key(one.name)...), name)
		case !one.isSwitch && !isText:
			return nil, fmt.Errorf("%sthe setting %s takes a text in quotes", placeOf(text, key(one.name)...), name)
		}
		settings = append(settings, Setting{name, one.flag, fmt.Sprint(value), placeOf(text, key(one.name)...)})
	}
	if len(values) > 0 {
		unknown := slices.Min(slices.Collect(maps.Keys(values)))
		return nil, fmt.Errorf("%sdisco has no setting %q %s; it has %s", placeOf(text, key(unknown)...), Printable(unknown), where(section), names(section))
	}
	return settings, nil
}

// where says in words where a section's settings are in the file.
func where(section string) string {
	if section == "" {
		return "at the top of the file"
	}
	return "in the section [" + section + "]"
}

func names(section string) string {
	var names []string
	for _, one := range known(section) {
		names = append(names, one.name)
	}
	if section == "" {
		names = append(names, "the section ["+pluginSection+"]")
	}
	return strings.Join(names, ", ")
}

// placeOf returns the line of a text on which a setting or a section is, as in "line 3: ",
// and nothing where the library does not give it. The library gives the place of a key only
// for one that a struct does not have, so it is given structs that have none.
func placeOf(text []byte, key ...string) string {
	for _, none := range []any{&struct{}{}, &struct {
		Plugins struct{} `toml:"plugins"`
	}{}} {
		err := toml.NewDecoder(bytes.NewReader(text)).DisallowUnknownFields().Decode(none)
		missing, is := errors.AsType[*toml.StrictMissingError](err)
		if !is {
			continue
		}
		for _, one := range missing.Errors {
			if found := one.Key(); len(found) >= len(key) && slices.Equal(found[:len(key)], key) {
				line, _ := one.Position()
				return fmt.Sprintf("line %d: ", line)
			}
		}
	}
	return ""
}

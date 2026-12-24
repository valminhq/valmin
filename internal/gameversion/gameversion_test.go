package gameversion

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The fixtures are compiled from the .cs file beside each, as a library with optimisations on and
// without the standard library, with the constants of a real build.
var fixtures = map[string]Facts{
	"one-zero.dll":     {Game: "1.0.32", World: 42, Network: 42, Item: 110},
	"pre-one-zero.dll": {Game: "0.221.12", World: 37, Network: 36, Item: 106},
}

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// serverWith returns a server folder whose game code is raw.
func serverWith(t *testing.T, raw []byte) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, filepath.FromSlash(assemblyFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadStatesABuildsVersions(t *testing.T) {
	t.Parallel()
	for name, want := range fixtures {
		got, err := Read(serverWith(t, fixture(t, name)))
		if err != nil || got != want {
			t.Errorf("Read(%s) = %+v, %v, want %+v", name, got, err, want)
		}
	}
}

// TestReadRealBuilds reads the builds under VALMIN_REAL_BUILDS, one folder per game version, and
// expects what their own logs and saves say.
func TestReadRealBuilds(t *testing.T) {
	t.Parallel()
	root := os.Getenv("VALMIN_REAL_BUILDS")
	if root == "" {
		t.Skip("VALMIN_REAL_BUILDS names no folder of real builds")
	}
	for dir, want := range map[string]Facts{
		"1.0.32": {Game: "1.0.32", World: 42, Network: 42, Item: 110},
		"1.0.21": {Game: "1.0.21", World: 42, Network: 41, Item: 110},
		"pre1.0": {Game: "0.221.12", World: 37, Network: 36, Item: 106},
	} {
		got, err := Read(filepath.Join(root, dir))
		if err != nil || got != want {
			t.Errorf("Read(%s) = %+v, %v, want %+v", dir, got, err, want)
		}
	}
}

// TestReadNeverGuesses asserts code that is missing, damaged or not the game's is an error rather
// than versions of zero.
func TestReadNeverGuesses(t *testing.T) {
	t.Parallel()
	whole := fixture(t, "one-zero.dll")
	renamed := replaceOnce(t, whole, "c_WorldVersion\x00", "c_WorldVersiom\x00")
	for name, raw := range map[string][]byte{
		"empty":                     {},
		"a script":                  []byte("#!/bin/sh\necho stub valheim server\n"),
		"cut in the headers":        whole[:200],
		"cut in the metadata":       whole[:len(whole)/2],
		"without the world version": renamed,
		"without the class":         replaceOnce(t, whole, "CurrentVersion\x00", "CurrentVersiom\x00"),
		"with negative versions":    replaceOnce(t, whole, "\x04\x2a\x00\x00\x00", "\x04\xff\xff\xff\xff"),
		"with huge versions":        replaceOnce(t, whole, "\x04\x2a\x00\x00\x00", "\x04\xff\xff\xff\x7f"),
		"with two classes":          twoClasses(t),
	} {
		if got, err := Read(serverWith(t, raw)); !errors.Is(err, ErrUnknown) || got != (Facts{}) {
			t.Errorf("%s: Read = %+v, %v, want ErrUnknown", name, got, err)
		}
	}
	if _, err := Read(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a folder without the game: Read = %v, want fs.ErrNotExist", err)
	}
}

// TestReadWithoutAGameVersion asserts the numbers that decide what a build opens do not depend on the
// one that is only shown.
func TestReadWithoutAGameVersion(t *testing.T) {
	t.Parallel()
	whole := fixture(t, "one-zero.dll")
	noClass := replaceOnce(t, whole, "\x00GameVersion\x00", "\x00GameVersiom\x00")
	want := Facts{World: 42, Network: 42, Item: 110}
	for name, raw := range map[string][]byte{
		"no initialiser":             replaceOnce(t, whole, ".cctor\x00", ".cctoz\x00"),
		"another field first":        replaceOnce(t, whole, "<CurrentVersion>k", "<EarlierVersion>k"),
		"no class for the object":    noClass,
		"an object of another class": replaceOnce(t, noClass, "VersionNotes\x00", "GameVersion\x00\x00"),
	} {
		if got, err := Read(serverWith(t, raw)); err != nil || got != want {
			t.Errorf("%s: Read = %+v, %v, want %+v", name, got, err, want)
		}
	}
}

// twoClasses returns a fixture with a second class called Version, whose constants agree with the
// first's.
func twoClasses(t *testing.T) []byte {
	t.Helper()
	raw := replaceOnce(t, fixture(t, "one-zero.dll"), "VersionNotes\x00", "Version\x00otes\x00")
	return replaceOnce(t, raw, "\x04\x08\x00\x00\x00", "\x04\x2a\x00\x00\x00")
}

// TestTypeNamedRefusesTwo asserts neither of two classes with one name is chosen.
func TestTypeNamedRefusesTwo(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		raw  []byte
		want bool
	}{
		"one": {fixture(t, "one-zero.dll"), true},
		"two": {twoClasses(t), false},
	} {
		a, err := openAssembly(tt.raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := a.typeNamed(versionType); ok != tt.want {
			t.Errorf("%s: typeNamed = %v, want %v", name, ok, tt.want)
		}
	}
}

// TestConstantsAreNotCollected asserts a file that repeats one constant a hundred thousand times costs
// no memory for each. Allocations are counted for the whole process, so it does not run in parallel.
func TestConstantsAreNotCollected(t *testing.T) {
	const repeats = 100_000
	a, err := openAssembly(fixture(t, "one-zero.dll"))
	if err != nil {
		t.Fatal(err)
	}
	version, ok := a.typeNamed(versionType)
	if !ok {
		t.Fatal("the fixture has no class Version")
	}
	var row []byte
	for i := 1; i <= a.rows[tableConstant] && row == nil; i++ {
		if r := a.row(tableConstant, i); a.u16(r, 2)>>2 == version.firstField {
			row = r
		}
	}
	a.tables, a.rows[tableConstant], a.offset[tableConstant] = bytes.Repeat(row, repeats), repeats, 0
	seen := 0
	allocations := testing.AllocsPerRun(1, func() {
		seen = 0
		for range a.constants(version) {
			seen++
		}
	})
	if seen != repeats || allocations > 10 {
		t.Errorf("read %d constants with %.0f allocations, want %d with almost none", seen, allocations, repeats)
	}
}

// TestFirstObjectStopsEarly asserts code that is not up to three small numbers, a constructor and a
// field of this assembly gives no object.
func TestFirstObjectStopsEarly(t *testing.T) {
	t.Parallel()
	const (
		create, foreign = "\x73\x05\x00\x00\x06", "\x73\x05\x00\x00\x0a"
		store           = "\x80\x07\x00\x00\x04"
	)
	for name, tt := range map[string]struct {
		code string
		args []int
	}{
		"a version":                      {"\x17\x16\x1f\x20" + create + store, []int{1, 0, 32}},
		"a long number":                  {"\x16\x20\xdd\x00\x00\x00\x1f\x0c" + create + store, []int{0, 221, 12}},
		"another assembly's constructor": {"\x17\x16\x1f\x20" + foreign + store, nil},
		"another assembly's field":       {"\x17\x16\x1f\x20" + create + "\x80\x07\x00\x00\x0a", nil},
		"an object not stored":           {"\x17\x16\x1f\x20" + create + "\x26\x07\x00\x00\x04", nil},
		"a call, not a constructor":      {"\x17\x16\x1f\x20\x28" + create[1:] + store, nil},
		"four numbers":                   {"\x17\x17\x17\x17" + create + store, nil},
		"a negative number":              {"\x17\x16\x1f\xff" + create + store, nil},
		"another instruction":            {"\x17\x00\x17" + create + store, nil},
		"an end within the field":        {"\x17\x16\x1f\x20" + create + "\x80\x07", nil},
		"no constructor":                 {"\x17\x16\x17", nil},
	} {
		got, ok := firstObject([]byte(tt.code))
		if ok != (tt.args != nil) {
			t.Errorf("%s: firstObject = %+v, %v", name, got, ok)
		}
		if ok && (!slices.Equal(got.args, tt.args) || got.constructor != 5 || got.field != 7) {
			t.Errorf("%s: firstObject = %+v, want %v, constructor 5 and field 7", name, got, tt.args)
		}
	}
}

// TestTakeRefusesTwoAnswers asserts constants that disagree are not settled by their order.
func TestTakeRefusesTwoAnswers(t *testing.T) {
	t.Parallel()
	var f Facts
	if err := f.take(constant{[]byte("m_worldVersion"), 37}); err != nil {
		t.Fatal(err)
	}
	if err := f.take(constant{[]byte("c_WorldVersion"), 37}); err != nil {
		t.Errorf("the same value twice = %v, want nil", err)
	}
	if err := new(Facts).take(constant{[]byte("m_worldVersion"), 0}); !errors.Is(err, ErrUnknown) {
		t.Errorf("a version of zero = %v, want ErrUnknown", err)
	}
	if err := f.take(constant{[]byte("c_WorldVersion"), 42}); !errors.Is(err, ErrUnknown) {
		t.Errorf("two values = %v, want ErrUnknown", err)
	}
}

// FuzzParse asserts no input makes the reader panic or report versions it did not find.
func FuzzParse(f *testing.F) {
	for name := range fixtures {
		f.Add(fixture(f, name))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		facts, err := parse(raw)
		if err != nil && facts != (Facts{}) {
			t.Errorf("parse = %+v with error %v", facts, err)
		}
		if err == nil && (min(facts.World, facts.Network) <= 0 || max(facts.World, facts.Network) > highestNumber) {
			t.Errorf("parse = %+v without an error", facts)
		}
	})
}

// replaceOnce returns raw with its only occurrence of old replaced by a string of the same length.
func replaceOnce(t *testing.T, raw []byte, old, with string) []byte {
	t.Helper()
	if n := bytes.Count(raw, []byte(old)); n != 1 || len(old) != len(with) {
		t.Fatalf("%q occurs %d times", old, n)
	}
	return bytes.Replace(raw, []byte(old), []byte(with), 1)
}

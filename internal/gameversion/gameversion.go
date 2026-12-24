// Package gameversion reads the version numbers a Valheim dedicated server build was compiled with
// from its own code, so what a build can open and who can join it are known without starting it.
package gameversion

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

// assemblyFile holds the game's code, relative to a server folder.
const assemblyFile = "valheim_server_Data/Managed/assembly_valheim.dll"

// maxAssemblyBytes bounds what Read loads. The largest measured assembly is 2.5 MB.
const maxAssemblyBytes = 16 << 20

// highestNumber is the largest version number believed. A larger one is damage or a lie.
const highestNumber = 9999

const (
	// versionType is the class whose constants are the version numbers.
	versionType = "Version"
	// gameVersionType is the class of the object that holds the version players see, and
	// gameVersionField the field of versionType it is in. Other fields hold older versions.
	gameVersionType  = "GameVersion"
	gameVersionField = "<CurrentVersion>k__BackingField"
)

// ErrUnknown reports a server whose code does not state its versions in a known way.
var ErrUnknown = errors.New("the build does not state its versions")

// Facts are the version numbers a build states about itself.
type Facts struct {
	// Game is the version players see, such as 1.0.32, empty when the build does not state it.
	Game string
	// World is the save version the build writes, and the highest it opens.
	World int
	// Network must be equal on a server and the players who join it.
	Network int
	// Item is the version items in chests are saved with, 0 when the build does not state it.
	Item int
}

// Read returns the facts of the build installed in serverDir, or an error wrapping ErrUnknown when
// its code does not state them. The file is not trusted: a game server can write its own folder.
func Read(serverDir string) (Facts, error) {
	root, err := os.OpenRoot(serverDir)
	if err != nil {
		return Facts{}, fmt.Errorf("open the server folder: %w", err)
	}
	defer func() { _ = root.Close() }()
	f, info, err := fsutil.OpenRegularIn(root, assemblyFile)
	if err != nil {
		return Facts{}, fmt.Errorf("open the game's code: %w", err)
	}
	defer func() { _ = f.Close() }()
	if info.Size() > maxAssemblyBytes {
		return Facts{}, fmt.Errorf("%w: its code is %d bytes", ErrUnknown, info.Size())
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxAssemblyBytes))
	if err != nil {
		return Facts{}, fmt.Errorf("read the game's code: %w", err)
	}
	return parse(raw)
}

// parse reads the facts from the bytes of the game's assembly.
func parse(raw []byte) (Facts, error) {
	a, err := openAssembly(raw)
	if err != nil {
		return Facts{}, fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	t, ok := a.typeNamed(versionType)
	if !ok {
		return Facts{}, fmt.Errorf("%w: it has no single class %s", ErrUnknown, versionType)
	}
	var f Facts
	for c := range a.constants(t) {
		if err := f.take(c); err != nil {
			return Facts{}, err
		}
	}
	f.Game = gameVersion(a.initialArgs(t, gameVersionType, gameVersionField))
	if a.short {
		return Facts{}, fmt.Errorf("%w: its code is cut short", ErrUnknown)
	}
	if f.World <= 0 || f.Network <= 0 {
		return Facts{}, fmt.Errorf("%w: world version %d, network version %d", ErrUnknown, f.World, f.Network)
	}
	return f, nil
}

// take records c when it is one of the version numbers. Their names carry a prefix that changed
// between releases, c_ since 1.0 and m_ before, and so did their case. One out of range and two that
// disagree are errors.
func (f *Facts) take(c constant) error {
	name := bytes.TrimPrefix(bytes.TrimPrefix(c.name, []byte("c_")), []byte("m_"))
	var into *int
	switch {
	case bytes.EqualFold(name, []byte("worldversion")):
		into = &f.World
	case bytes.EqualFold(name, []byte("networkversion")):
		into = &f.Network
	case bytes.EqualFold(name, []byte("itemdataversion")):
		into = &f.Item
	default:
		return nil
	}
	if c.value < 1 || c.value > highestNumber {
		return fmt.Errorf("%w: %s is %d", ErrUnknown, c.name, c.value)
	}
	if *into != 0 && *into != c.value {
		return fmt.Errorf("%w: %s is both %d and %d", ErrUnknown, c.name, *into, c.value)
	}
	*into = c.value
	return nil
}

// gameVersionParts is how many numbers the version players see has.
const gameVersionParts = 3

// gameVersion renders the arguments of the build's version object, major, minor and patch, or "" for
// anything else.
func gameVersion(args []int) string {
	if len(args) != gameVersionParts {
		return ""
	}
	for _, n := range args {
		if n > highestNumber {
			return ""
		}
	}
	return fmt.Sprintf("%d.%d.%d", args[0], args[1], args[2])
}

package manager

import (
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/store"
)

// TestCheckpointName asserts the setup saved before a change names the packages moving to
// another version, else the packages being added with requested ones first, at most two of
// them, and falls back to a general name otherwise.
func TestCheckpointName(t *testing.T) {
	t.Parallel()
	installed := &store.InstanceMod{}
	update := func(name string) *stagedPackage { return &stagedPackage{fullName: name, prev: installed} }
	tests := []struct {
		name string
		pkgs []*stagedPackage
		want string
	}{
		{"new package", []*stagedPackage{{fullName: "Ns-New"}}, "Before installing Ns-New"},
		{
			"new package with dependencies",
			[]*stagedPackage{
				{fullName: "Ns-Dep", transitive: true},
				{fullName: "Ns-New"},
				{fullName: "Ns-Lib", transitive: true},
			},
			"Before installing Ns-New, Ns-Dep and 1 more",
		},
		{"removal only", []*stagedPackage{{fullName: "Ns-Old", prev: installed, remove: true}}, "Before changing mods"},
		{"one update", []*stagedPackage{update("Ns-A"), {fullName: "Ns-New"}}, "Before updating Ns-A"},
		{"two updates", []*stagedPackage{update("Ns-A"), update("Ns-B")}, "Before updating Ns-A and Ns-B"},
		{
			"four updates",
			[]*stagedPackage{update("Ns-A"), update("Ns-B"), update("Ns-C"), update("Ns-D")},
			"Before updating Ns-A, Ns-B and 2 more",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := checkpointName(tt.pkgs); got != tt.want {
				t.Errorf("checkpointName = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestOnlyANamedPackageCountsAsLowered asserts an install skips the version left by a package it names, and not
// that of one a modpack moves along or of one it removes.
func TestOnlyANamedPackageCountsAsLowered(t *testing.T) {
	t.Parallel()
	newer := &store.InstanceMod{Version: "2.0.0"}
	got := movesOf([]*stagedPackage{
		{fullName: "Ns-Pack", version: "1.0.0", prev: newer, requested: true},
		{fullName: "Ns-Member", version: "1.0.0", prev: newer},
		{fullName: "Ns-Raised", version: "3.0.0", prev: newer, requested: true},
		{fullName: "Ns-New", version: "1.0.0"},
		{fullName: "Ns-Gone", prev: newer, remove: true},
	})
	want := []store.ModMove{
		{FullName: "Ns-Pack", Version: "1.0.0", LoweredFrom: "2.0.0"},
		{FullName: "Ns-Member", Version: "1.0.0"},
		{FullName: "Ns-Raised", Version: "3.0.0"},
		{FullName: "Ns-New", Version: "1.0.0"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("moves = %+v, want %+v", got, want)
	}
}

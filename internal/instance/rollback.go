package instance

import "path/filepath"

// RollbackDir is where a restore of a saved version unpacks it and keeps the files it replaces. It is outside
// server/ and worlds/, so neither the game nor a world backup sees it.
func RollbackDir(dataDir string) string { return filepath.Join(dataDir, ".rollback") }

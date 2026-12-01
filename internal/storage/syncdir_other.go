//go:build !linux

package storage

// SyncDir leaves directory durability to the filesystem on non-Linux builds.
func SyncDir(string) error { return nil }

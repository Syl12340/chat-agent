package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func shellDisk(path string) *shellDiskStatus {
	var fs syscall.Statfs_t
	if syscall.Statfs(path, &fs) != nil || fs.Bsize <= 0 {
		return nil
	}
	return &shellDiskStatus{
		TotalBytes: fs.Blocks * uint64(fs.Bsize),
		FreeBytes:  fs.Bavail * uint64(fs.Bsize),
		FreeInodes: fs.Ffree,
	}
}

func verifyShellVolume(state, workspace, scratch string) (shellDiskStatus, error) {
	var receipts, project, temp, home syscall.Stat_t
	budget := shellDisk(workspace)
	if budget == nil || budget.TotalBytes > 4<<30 || !filepath.IsAbs(scratch) ||
		syscall.Stat(state, &receipts) != nil || syscall.Stat(workspace, &project) != nil ||
		syscall.Lstat(scratch, &temp) != nil || syscall.Lstat(filepath.Join(state, "homes"), &home) != nil ||
		project.Dev == receipts.Dev || project.Dev != temp.Dev || project.Dev != home.Dev ||
		temp.Mode&syscall.S_IFMT != syscall.S_IFDIR || home.Mode&syscall.S_IFMT != syscall.S_IFDIR ||
		temp.Uid != uint32(os.Geteuid()) || temp.Mode&0077 != 0 {
		return shellDiskStatus{}, errors.New("workspace, scratch and HOME require a dedicated bounded filesystem separate from shell receipts")
	}
	return *budget, nil
}

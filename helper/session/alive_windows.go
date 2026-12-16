package session

import "syscall"

// processAlive reports whether a process with this id still runs. An ended
// process can still be opened while anything holds a handle to it, so its
// exit code is read: STILL_ACTIVE (259) means running.
func processAlive(pid int) bool {
	const queryLimited = 0x1000 // PROCESS_QUERY_LIMITED_INFORMATION
	h, err := syscall.OpenProcess(queryLimited, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true // cannot tell: keep the folder
	}
	return code == 259
}

package local

import "os"

// keepOwner has nothing to do on Windows: files get their rights from the folder.
func keepOwner(string, *os.File) error { return nil }

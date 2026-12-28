package edits

import (
	"path/filepath"
	"slices"
	"strings"
)

// reservedNames are refused by OneDrive, with or without an extension.
var reservedNames = []string{
	"CON", "PRN", "AUX", "NUL",
	"COM0", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
	"LPT0", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
}

// validName reports whether OneDrive accepts name. Checking before creating
// gives the program an error at once, instead of a file that never uploads.
func validName(name string) bool {
	if name == "" || strings.ContainsAny(name, `"*:<>?/\|`) {
		return false
	}
	if strings.TrimSpace(name) != name || strings.HasSuffix(name, ".") {
		return false
	}
	if strings.EqualFold(name, "desktop.ini") || strings.EqualFold(name, ".lock") {
		return false
	}
	stem, _, _ := strings.Cut(name, ".")
	return !slices.Contains(reservedNames, strings.ToUpper(stem))
}

// localOnlyPatterns match the lock and swap files that editors keep next to an
// open document: vim, LibreOffice, Kate and Microsoft Office.
var localOnlyPatterns = []string{".*.sw[a-p]", ".~lock.*#", ".*.kate-swp", "~$*"}

// LocalOnly reports whether a file called name is never uploaded.
func LocalOnly(name string) bool {
	return slices.ContainsFunc(localOnlyPatterns, func(pattern string) bool {
		ok, err := filepath.Match(pattern, name)
		return ok && err == nil
	})
}

// isTrash reports whether name is the trash folder that file managers create
// at the top of a mount. Without it they use the one in the home folder, and
// what is deleted goes to OneDrive's recycle bin.
func isTrash(name string) bool {
	return name == ".Trash" || strings.HasPrefix(name, ".Trash-")
}

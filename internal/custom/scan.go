package custom

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// maxScanFiles bounds a scan, in case a root points at a whole disk.
const maxScanFiles = 50000

// Item is a game file found by a scan.
type Item struct {
	Path string
	Root ScanRoot
	Name string
	Size int64
	// TitleID is a 16-hex-digit id found in the file name ("[0100...]"), as
	// release groups name Nintendo Switch dumps. Lowercase.
	TitleID string
}

// scanRoot lists the game files of r. Problems that leave the root usable
// (an unreadable subfolder) come back as warnings.
func scanRoot(r ScanRoot) (items []Item, warnings []string, err error) {
	st, err := os.Stat(r.Path)
	if err != nil {
		return nil, nil, err
	}
	if !st.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a folder", r.Path)
	}
	exts := map[string]bool{}
	for _, e := range r.Extensions {
		exts[strings.ToLower(e)] = true
	}
	var exclude *regexp.Regexp
	if r.Exclude != "" {
		exclude, _ = regexp.Compile(r.Exclude) // validated
	}
	recursive := boolOr(r.Recursive, true)
	skipUpdates := boolOr(r.SkipUpdates, false)
	clean := boolOr(r.CleanNames, false)
	count := 0
	walkErr := filepath.WalkDir(r.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == r.Path {
				return err
			}
			warnings = append(warnings, err.Error())
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != r.Path && (!recursive || strings.HasPrefix(d.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if count++; count > maxScanFiles {
			return errTooMany
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") || !exts[strings.ToLower(filepath.Ext(name))] {
			return nil
		}
		if exclude != nil && exclude.MatchString(name) {
			return nil
		}
		if skipUpdates && !IsBaseGame(name) {
			return nil
		}
		it := Item{Path: path, Root: r, TitleID: TitleID(name)}
		if info, err := d.Info(); err == nil {
			it.Size = info.Size()
		}
		it.Name = strings.TrimSuffix(name, filepath.Ext(name))
		if clean {
			it.Name = CleanName(name)
		}
		items = append(items, it)
		return nil
	})
	if errors.Is(walkErr, errTooMany) {
		warnings = append(warnings, fmt.Sprintf("%s: stopped after %d files", r.Path, maxScanFiles))
	} else if walkErr != nil {
		return items, warnings, walkErr
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, warnings, nil
}

var errTooMany = errors.New("too many files")

var (
	reVersionTag = regexp.MustCompile(`\[v(\d+)\]`)
	reUpdateDLC  = regexp.MustCompile(`(?i)\b(update|dlc)\b`)
	reTitleID    = regexp.MustCompile(`\[([0-9a-fA-F]{16})\]`)
	reBrackets   = regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)`)
	reVersion    = regexp.MustCompile(`\b[Vv]\d+(\.\d+)*\b.*$`)
	reDumpTags   = regexp.MustCompile(`\b(Eur|EUR|USA|US|JPN|Incl\.?.*|NSP|XCI|NSZ|XCZ|SuperXCi|CLC)\b.*$`)
	reSpaces     = regexp.MustCompile(`\s+`)
)

// IsBaseGame reports whether a file is a base game rather than an update or
// a DLC. Switch 2 bundles (.nup, .nx) hold base, updates and DLC together.
func IsBaseGame(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".nup", ".nx":
		return true
	}
	if reUpdateDLC.MatchString(file) {
		return false
	}
	m := reVersionTag.FindStringSubmatch(file)
	return m == nil || m[1] == "0"
}

// TitleID returns the 16-hex-digit title id of a file name, lowercase, or "".
func TitleID(file string) string {
	m := reTitleID.FindStringSubmatch(file)
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}

// CleanName strips the release tags of a dump file name:
// "Metroid Dread V2.1.0 Eur SuperXCi - CLC.xci" -> "Metroid Dread".
func CleanName(file string) string {
	stem := strings.TrimSuffix(file, filepath.Ext(file))
	t := reBrackets.ReplaceAllString(stem, "")
	t = reVersion.ReplaceAllString(t, "")
	t = reDumpTags.ReplaceAllString(t, "")
	t = strings.Trim(reSpaces.ReplaceAllString(t, " "), " -_")
	if t == "" {
		return stem
	}
	return t
}

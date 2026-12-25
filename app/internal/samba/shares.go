package samba

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var shareNameRx = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func CheckSmbConfIncludesIndex(smbConfPath string, indexPath string) error {
	b, err := os.ReadFile(smbConfPath)
	if err != nil {
		return err
	}
	scanner := bufio.NewScanner(strings.NewReader(string(b)))
	global := true // Samba treats directives before the first section as global.
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			global = strings.EqualFold(strings.TrimSpace(line[1:len(line)-1]), "global")
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if global && ok && strings.EqualFold(strings.TrimSpace(key), "include") && strings.Trim(strings.TrimSpace(value), `"`) == indexPath {
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return fmt.Errorf("missing global include in smb.conf: include = %s", indexPath)
}

func ShareSnippetPath(dir, indexPath, name string) (string, error) {
	if !shareNameRx.MatchString(name) || name == "." || name == ".." ||
		strings.EqualFold(name, "global") || strings.EqualFold(name, "homes") || strings.EqualFold(name, "printers") {
		return "", fmt.Errorf("invalid or reserved share name")
	}
	file := filepath.Join(dir, name+".conf")
	fileAbs, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	indexAbs, err := filepath.Abs(indexPath)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(fileAbs, indexAbs) {
		return "", fmt.Errorf("share name is reserved for the shares index")
	}
	return file, nil
}

type CreateShareOptions struct {
	Name       string
	Path       string
	ReadOnly   bool
	Browseable bool
	ValidUsers string // e.g. "vater, @eltern"
}

func CreateShareSnippet(snippetDir string, opt CreateShareOptions) (string, error) {
	name := strings.TrimSpace(opt.Name)
	if name == "" || !shareNameRx.MatchString(name) {
		return "", fmt.Errorf("invalid share name (use letters, numbers, . _ -)")
	}

	path := strings.TrimSpace(opt.Path)
	if !filepath.IsAbs(path) || strings.ContainsAny(path+opt.ValidUsers, "\r\n\x00\\") {
		return "", fmt.Errorf("path must be an absolute path")
	}

	file := filepath.Join(snippetDir, name+".conf")
	if err := os.MkdirAll(snippetDir, 0755); err != nil {
		return "", err
	}

	ro := "no"
	if opt.ReadOnly {
		ro = "yes"
	}
	br := "yes"
	if !opt.Browseable {
		br = "no"
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("path = %s\n", path))
	b.WriteString(fmt.Sprintf("read only = %s\n", ro))
	b.WriteString(fmt.Sprintf("browseable = %s\n", br))
	b.WriteString("guest ok = no\n")

	vu := strings.TrimSpace(opt.ValidUsers)
	if vu != "" {
		parts := strings.Split(vu, ",")
		var cleaned []string
		for _, p := range parts {
			if c := strings.TrimSpace(p); c != "" {
				cleaned = append(cleaned, c)
			}
		}
		if len(cleaned) > 0 {
			b.WriteString(fmt.Sprintf("valid users = %s\n", strings.Join(cleaned, ", ")))
		}
	}

	// Optional Defaults (wenn du willst – passt zu deinen anderen Shares)
	b.WriteString("create mask = 0660\n")
	b.WriteString("directory mask = 0770\n")

	// Wichtig: Datei endet mit Newline
	b.WriteString("\n")

	if err := atomicWrite(file, []byte(b.String()), 0644, true); err != nil {
		return "", err
	}
	return file, nil
}

func atomicWrite(path string, data []byte, mode os.FileMode, exclusive bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".samba-admin-ui-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	if exclusive {
		return os.Link(f.Name(), path) // atomic publication that refuses existing files
	}
	return os.Rename(f.Name(), path)
}

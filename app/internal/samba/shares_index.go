package samba

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func indexBlock(name, file string, disabled bool) string {
	extra := ""
	if disabled {
		extra = "   available = no\n   browseable = no\n"
	}
	return fmt.Sprintf("\n; samba-admin-ui:begin %s\n[%s]\n   include = %s\n%s; samba-admin-ui:end %s\n", name, name, file, extra, name)
}

type fileSnapshot struct {
	path   string
	data   []byte
	mode   os.FileMode
	exists bool
}

func snapshot(path string) (fileSnapshot, error) {
	s := fileSnapshot{path: path, mode: 0644}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if !info.Mode().IsRegular() {
		return s, fmt.Errorf("not a regular file: %s", path)
	}
	s.exists, s.mode = true, info.Mode().Perm()
	s.data, err = os.ReadFile(path)
	return s, err
}

func (s fileSnapshot) restore() error {
	if s.exists {
		return atomicWrite(s.path, s.data, s.mode, false)
	}
	if err := os.Remove(s.path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ApplyShareChange requires the caller to serialize changes to the index.
// A reload/validation failure restores both files, then tries to reload the old config.
func ApplyShareChange(conf, dir, indexPath, name, action string, options CreateShareOptions) error {
	if err := CheckSmbConfIncludesIndex(conf, indexPath); err != nil {
		return err
	}
	file, err := ShareSnippetPath(dir, indexPath, name)
	if err != nil {
		return err
	}
	index, err := snapshot(indexPath)
	if err != nil {
		return err
	}
	snippet, err := snapshot(file)
	if err != nil {
		return err
	}
	if a, e1 := os.Stat(indexPath); e1 == nil {
		if b, e2 := os.Stat(file); e2 == nil && os.SameFile(a, b) {
			return fmt.Errorf("share snippet and index are the same file")
		}
	}
	q := regexp.QuoteMeta(name)
	block := regexp.MustCompile(`(?ms)^; samba-admin-ui:begin ` + q + `\n.*?^; samba-admin-ui:end ` + q + `\n`)
	var updated []byte
	switch action {
	case "create":
		sections, _, err := ReadEffectiveConfig(conf)
		if err != nil {
			return err
		}
		if snippet.exists || regexp.MustCompile(`(?mi)^\s*\[`+q+`\]\s*$`).Match(index.data) {
			return fmt.Errorf("share already exists: %s", name)
		}
		for existing := range sections {
			if strings.EqualFold(existing, name) {
				return fmt.Errorf("share already exists: %s", name)
			}
		}
		options.Name = name
		if _, err := CreateShareSnippet(dir, options); err != nil {
			return err
		}
		updated = append(index.data, indexBlock(name, file, false)...)
	case "enable", "disable", "delete":
		if !snippet.exists || len(block.FindAllIndex(index.data, -1)) != 1 {
			return fmt.Errorf("share has no unique managed entry: %s", name)
		}
		updated = block.ReplaceAllFunc(index.data, func(_ []byte) []byte {
			if action == "delete" {
				return nil
			}
			return []byte(strings.TrimPrefix(indexBlock(name, file, action == "disable"), "\n"))
		})
	default:
		return fmt.Errorf("unknown share action: %s", action)
	}
	if err := os.MkdirAll(filepath.Dir(indexPath), 0755); err != nil {
		if action == "create" {
			return errors.Join(err, snippet.restore())
		}
		return err
	}
	if err := atomicWrite(indexPath, updated, index.mode, !index.exists); err != nil {
		if action == "create" {
			return errors.Join(err, snippet.restore())
		}
		return err
	}
	if action == "delete" {
		err = os.Remove(file)
	}
	if err == nil {
		if ok, msg := TestparmOK(conf); !ok {
			err = fmt.Errorf("validate Samba config: %s", msg)
		}
	}
	if err == nil {
		err = ReloadConfig()
	}
	if err != nil {
		return errors.Join(err, snippet.restore(), index.restore(), ReloadConfig())
	}
	return nil
}

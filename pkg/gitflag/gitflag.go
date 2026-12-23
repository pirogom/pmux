package gitflag

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"pmux/pkg/fileutil"
)

var mu sync.Mutex

func GetDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".pmux", "git-flags")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return dir, nil
}

func hashWorkDir(workDir string) string {
	cleaned := filepath.Clean(workDir)
	sum := sha256.Sum256([]byte(cleaned))
	return hex.EncodeToString(sum[:])
}

func getFlagsFile(workDir string) (string, error) {
	dir, err := GetDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, hashWorkDir(workDir)+".json"), nil
}

func normalizeHashes(hashes []string) []string {
	if len(hashes) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(hashes))
	out := make([]string, 0, len(hashes))
	for _, h := range hashes {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if _, exists := seen[h]; exists {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}

func Load(workDir string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	file, err := getFlagsFile(workDir)
	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(file); os.IsNotExist(err) {
		return []string{}, nil
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	hashes := []string{}
	if err := json.Unmarshal(data, &hashes); err != nil {
		if backup, berr := fileutil.BackupCorrupt(file, data); berr == nil {
			log.Printf("[gitflag] corrupt git flags file (%v); backup saved to %s", err, backup)
		}
		return []string{}, nil
	}
	return normalizeHashes(hashes), nil
}

func Save(workDir string, hashes []string) error {
	mu.Lock()
	defer mu.Unlock()

	file, err := getFlagsFile(workDir)
	if err != nil {
		return err
	}

	data, err := json.MarshalIndent(normalizeHashes(hashes), "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(file, data, 0600)
}

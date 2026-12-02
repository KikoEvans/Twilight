package store

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestDockerInitDBDoesNotCreateBackendTables(t *testing.T) {
	path := filepath.Join("..", "..", "deploy", "docker", "init-db.sql")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	content := string(data)
	// 剥离 SQL 单行注释后再检查语句，避免注释里的说明触发误报。
	lines := regexp.MustCompile(`(?m)^--.*$`).ReplaceAllString(content, "")
	if regexp.MustCompile(`(?i)\bCREATE\s+TABLE\b`).MatchString(lines) {
		t.Fatalf("%s must not pre-create backend tables; Go store owns PostgreSQL schema:\n%s", path, content)
	}
	if regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`).MatchString(lines) {
		t.Fatalf("%s must not seed twilight_state rows; Go store handles initial state seeding:\n%s", path, content)
	}
}

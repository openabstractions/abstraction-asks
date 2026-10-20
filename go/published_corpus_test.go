package asks

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var corpusProgram = regexp.MustCompile(`C:\\\\oa-test\\\\([^\\"]+)\\\\app\.exe`)

// publishedBook reads a Book a published version wrote, for owner. The
// corpus was recorded on Windows; on another system its records name the
// same programs under /oa-test, since a permission holds an absolute path.
// A program review keeps its recorded path: its name is a hash over it.
func publishedBook(t *testing.T, path, owner string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		raw = corpusProgram.ReplaceAll(raw, []byte("/oa-test/$1/app.exe"))
	}
	return bytes.ReplaceAll(raw, []byte("FIXTURE-ACCOUNT"), []byte(owner))
}

// corpusProgramPath is an absolute program path as the corpus names it.
func corpusProgramPath(name string) string {
	return filepath.Join(corpusRoot, strings.ReplaceAll(name, ".", "-"), "app.exe")
}

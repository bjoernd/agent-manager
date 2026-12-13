package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockCreatesTheConfigDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "crush", "crushrc")
	unlock, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	unlock, err = Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatal(err)
	}
}

package atomicfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestLockCreatesTheConfigDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "crush", "crushrc")
	unlock, err := Lock(context.Background(), path)
	testenv.Must(t, err)
	testenv.Must(t, unlock())
	unlock, err = Lock(context.Background(), path)
	testenv.Must(t, err)
	testenv.Must(t, unlock())
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatal(err)
	}
}

func TestLockRejectsAParentThatIsAFile(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	testenv.Must(t, os.WriteFile(parent, []byte("keep"), 0o600))
	if _, err := Lock(context.Background(), filepath.Join(parent, "crushrc")); err == nil {
		t.Fatal("Lock succeeded through a parent that is a file")
	}
}

func TestLockRejectsALockPathThatIsADirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crushrc")
	testenv.Must(t, os.Mkdir(path+".lock", 0o700))
	if _, err := Lock(context.Background(), path); err == nil {
		t.Fatal("Lock succeeded with a directory at its lock path")
	}
	testenv.Must(t, os.Remove(path+".lock"))
	unlock, err := Lock(context.Background(), path)
	testenv.Must(t, err)
	testenv.Must(t, unlock())
}

func TestLockHonorsContextWhileAnotherWriterHoldsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crushrc")
	unlock, err := Lock(context.Background(), path)
	testenv.Must(t, err)
	defer func() { testenv.Must(t, unlock()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Lock(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Lock error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Lock returned after %v", elapsed)
	}
}

func TestLockAcquiresAfterThePreviousWriterReleases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crushrc")
	unlock, err := Lock(context.Background(), path)
	testenv.Must(t, err)
	testenv.Must(t, unlock())

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err = Lock(ctx, path)
	testenv.Must(t, err)
	testenv.Must(t, unlock())
}

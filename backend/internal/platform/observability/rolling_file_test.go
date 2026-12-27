package observability_test

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
)

func writeRecord(t *testing.T, file *observability.RollingFile, record string) {
	t.Helper()
	if n, err := file.Write([]byte(record)); err != nil || n != len(record) {
		t.Fatalf("write: n=%d, err=%v", n, err)
	}
}

func assertLogContent(t *testing.T, path, want string) {
	t.Helper()
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	raw, readErr := root.ReadFile(filepath.Base(path))
	err = errors.Join(readErr, root.Close())
	if err != nil || string(raw) != want {
		t.Fatalf("%s: got %q, want %q, err=%v", path, raw, want, err)
	}
}

func Test_RollingFile_resumes_last_part_and_resets_at_local_hour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		options := observability.FileOptions{Root: t.TempDir(), MaxBytes: 6}
		dir := filepath.Join(options.Root, "blog-backend")
		hour := time.Now().Format("2006-01-02-15")
		first := observability.NewRollingFile(options, nil)
		writeRecord(t, first, "first\n")
		writeRecord(t, first, "a\n")
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}

		resumed := observability.NewRollingFile(options, nil)
		t.Cleanup(func() { _ = resumed.Close() })
		writeRecord(t, resumed, "b\n")
		// 虚拟时钟只跨过整点，不等待实际时间，也不改变主机时间。
		<-time.After(time.Hour)
		writeRecord(t, resumed, "next\n")

		assertLogContent(t, filepath.Join(dir, hour+".log"), "first\n")
		assertLogContent(t, filepath.Join(dir, hour+".001.log"), "a\nb\n")
		assertLogContent(t, filepath.Join(dir, time.Now().Format("2006-01-02-15")+".log"), "next\n")
	})
}

func Test_RollingFile_cleans_only_eligible_history(t *testing.T) {
	for _, tc := range []struct {
		name      string
		budget    int64
		expiry    time.Duration
		autoClean bool
		removeOld bool
	}{
		{"expired", 100, 24 * time.Hour, true, true},
		{"at capacity", 12, 7 * 24 * time.Hour, true, true},
		{"cleanup off", 12, 24 * time.Hour, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "blog-backend")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(dir, "2020-01-01-01.log")
			recent := filepath.Join(dir, "2020-01-01-02.001.log")
			unrelated := filepath.Join(dir, "manual.log")
			for _, path := range []string{old, recent, unrelated} {
				if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			stamp := time.Now().Add(-48 * time.Hour)
			if err := os.Chtimes(old, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			file := observability.NewRollingFile(observability.FileOptions{
				Root: root, MaxBytes: 10, MaxTotalBytes: tc.budget, MaxAge: tc.expiry, AutoClean: tc.autoClean,
			}, nil)
			t.Cleanup(func() { _ = file.Close() })

			writeRecord(t, file, "new\n")

			if tc.removeOld {
				if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("old log should be removed, got %v", err)
				}
			} else {
				assertLogContent(t, old, "old\n")
			}
			assertLogContent(t, recent, "old\n")
			assertLogContent(t, unrelated, "old\n")
		})
	}
}

func Test_RollingFile_retries_after_directory_becomes_available(t *testing.T) {
	root := filepath.Join(t.TempDir(), "logs")
	if err := os.WriteFile(root, []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	var console bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&console, nil))
	file := observability.NewRollingFile(observability.FileOptions{Root: root, MaxBytes: 100}, logger)
	t.Cleanup(func() { _ = file.Close() })
	writeRecord(t, file, "unavailable\n")
	assertLogContent(t, root, "occupied")
	if !bytes.Contains(console.Bytes(), []byte("level=WARN")) {
		t.Fatal("file failure was silent")
	}
	if err := os.Rename(root, root+".bak"); err != nil {
		t.Fatal(err)
	}

	writeRecord(t, file, "recovered\n")

	files, err := filepath.Glob(filepath.Join(root, "blog-backend", "*.log"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one recovered file, got %v, err=%v", files, err)
	}
	assertLogContent(t, files[0], "recovered\n")
}

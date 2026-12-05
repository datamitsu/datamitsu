package binmanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/digest"

	"github.com/datamitsu/datamitsu/internal/httpretry"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/datamitsu/datamitsu/internal/ldflags"
)

func TestDownloadFile(t *testing.T) {
	testContent := "test file content"

	t.Run("successful download", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(testContent))
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		filePath, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err != nil {
			t.Fatalf("downloadFile() error = %v", err)
		}

		if _, err := os.Stat(filePath); os.IsNotExist(err) {
			t.Errorf("downloaded file does not exist: %s", filePath)
		}

		content, err := os.ReadFile(filePath)
		if err != nil {
			t.Fatalf("failed to read downloaded file: %v", err)
		}
		if string(content) != testContent {
			t.Errorf("content mismatch: got %q, want %q", string(content), testContent)
		}

		if filepath.Dir(filePath) != tmpDir {
			t.Errorf("file not in temp dir: got %s, want %s", filepath.Dir(filePath), tmpDir)
		}
	})

	t.Run("HTTP 404 error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		_, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err == nil {
			t.Error("expected error for 404 status, got nil")
		}
	})

	t.Run("HTTP 500 error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		_, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err == nil {
			t.Error("expected error for 500 status, got nil")
		}
	})

	t.Run("connection refused", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		server.Close()

		tmpDir := t.TempDir()
		_, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err == nil {
			t.Error("expected error for refused connection, got nil")
		}
	})

	t.Run("creates destination directory", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(testContent))
		}))
		defer server.Close()

		tmpDir := t.TempDir()
		nestedDir := filepath.Join(tmpDir, "nested", "dir")

		filePath, err := downloadFile(context.Background(), server.URL, nestedDir)
		if err != nil {
			t.Fatalf("downloadFile() error = %v", err)
		}

		if _, err := os.Stat(nestedDir); os.IsNotExist(err) {
			t.Error("destination directory was not created")
		}

		if filepath.Dir(filePath) != nestedDir {
			t.Errorf("file not in nested dir: got %s, want %s", filepath.Dir(filePath), nestedDir)
		}
	})
}

func TestDownloadFileSizeLimit(t *testing.T) {
	t.Run("rejects oversized Content-Length before download", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(MaxBinarySize+1))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("small body"))
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		_, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err == nil {
			t.Fatal("expected error for oversized Content-Length, got nil")
		}
		if !strings.Contains(err.Error(), "too large") {
			t.Errorf("unexpected error message: %v", err)
		}

		files, _ := os.ReadDir(tmpDir)
		if len(files) > 0 {
			t.Error("temporary file was not cleaned up after size rejection")
		}
	})

	t.Run("accepts file with Content-Length below MaxBinarySize", func(t *testing.T) {
		body := []byte("small file content")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		_, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err != nil {
			t.Fatalf("expected no error for Content-Length below MaxBinarySize, got: %v", err)
		}
	})

	t.Run("rejects body that exceeds MaxBinarySize without Content-Length", func(t *testing.T) {
		oversized := make([]byte, MaxBinarySize+1024)
		for i := range oversized {
			oversized[i] = 'x'
		}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(oversized)
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		_, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err == nil {
			t.Fatal("expected error for oversized download without Content-Length, got nil")
		}
		if !strings.Contains(err.Error(), "too large") {
			t.Errorf("unexpected error message: %v", err)
		}

		files, _ := os.ReadDir(tmpDir)
		if len(files) > 0 {
			t.Error("temporary file was not cleaned up after size rejection")
		}
	})
}

func TestDownloadAndVerify(t *testing.T) {
	testContent := "test file content for hash verification"
	hash := digest.SHA256Of([]byte(testContent))
	expectedHash := hash.Hex()

	t.Run("successful download and verification", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			if _, err := w.Write([]byte(testContent)); err != nil {
				t.Errorf("failed to write response: %v", err)
			}
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		filePath, err := downloadAndVerifyWithName(context.Background(), server.URL, expectedHash, tmpDir, "")
		if err != nil {
			t.Fatalf("downloadAndVerifyWithName() error = %v", err)
		}

		if _, err := os.Stat(filePath); os.IsNotExist(err) {
			t.Errorf("downloaded file does not exist: %s", filePath)
		}
	})

	t.Run("hash verification fails", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			if _, err := w.Write([]byte("different content")); err != nil {
				t.Errorf("failed to write response: %v", err)
			}
		}))
		defer server.Close()

		tmpDir := t.TempDir()

		_, err := downloadAndVerifyWithName(context.Background(), server.URL, expectedHash, tmpDir, "")
		if err == nil {
			t.Error("expected hash verification error, got nil")
		}

		files, _ := os.ReadDir(tmpDir)
		if len(files) > 0 {
			t.Error("temporary file was not cleaned up after failed verification")
		}
	})

	t.Run("download fails", func(t *testing.T) {
		setFastRetries(t) // connection-refused is retryable; keep the retry loop quick
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		server.Close()

		tmpDir := t.TempDir()
		_, err := downloadAndVerifyWithName(context.Background(), server.URL, expectedHash, tmpDir, "")
		if err == nil {
			t.Error("expected download error, got nil")
		}
	})
}

func TestRedirectPolicy(t *testing.T) {
	t.Run("rejects HTTPS to HTTP downgrade", func(t *testing.T) {
		httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("content"))
		}))
		defer httpServer.Close()

		httpsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, httpServer.URL, http.StatusFound)
		}))
		defer httpsServer.Close()

		// Use a client with the TLS test certificate but with our redirect policy.
		// httpClient uses its own Transport, so we create a test-specific client
		// that shares our CheckRedirect policy but trusts the test TLS cert.
		tlsClient := &http.Client{
			Jar:           nil,
			Timeout:       0,
			Transport:     httpsServer.Client().Transport,
			CheckRedirect: httpClient.CheckRedirect,
		}

		resp, err := tlsClient.Get(httpsServer.URL)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Fatal("expected error for HTTPS to HTTP redirect, got nil")
		}
		if !strings.Contains(err.Error(), "HTTPS to HTTP redirect rejected") {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("rejects after 10 redirects", func(t *testing.T) {
		redirectCount := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirectCount++
			http.Redirect(w, r, "/", http.StatusFound)
		}))
		defer server.Close()

		tmpDir := t.TempDir()
		_, err := downloadFile(context.Background(), server.URL, tmpDir)
		if err == nil {
			t.Fatal("expected error after too many redirects, got nil")
		}
		if !strings.Contains(err.Error(), "redirect") {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("allows HTTP to HTTP redirect", func(t *testing.T) {
		finalServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("final content"))
		}))
		defer finalServer.Close()

		redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, finalServer.URL, http.StatusFound)
		}))
		defer redirectServer.Close()

		tmpDir := t.TempDir()
		_, err := downloadFile(context.Background(), redirectServer.URL, tmpDir)
		if err != nil {
			t.Fatalf("expected success for HTTP to HTTP redirect, got: %v", err)
		}
	})
}

func TestMoveFile(t *testing.T) {
	t.Run("successful move", func(t *testing.T) {
		tmpDir := t.TempDir()

		srcPath := filepath.Join(tmpDir, "source.txt")
		testContent := []byte("test content")
		if err := os.WriteFile(srcPath, testContent, 0o644); err != nil {
			t.Fatalf("failed to create source file: %v", err)
		}

		dstPath := filepath.Join(tmpDir, "dest.txt")
		if err := moveFile(srcPath, dstPath); err != nil {
			t.Fatalf("moveFile() error = %v", err)
		}

		if _, err := os.Stat(srcPath); !os.IsNotExist(err) {
			t.Error("source file still exists after move")
		}

		content, err := os.ReadFile(dstPath)
		if err != nil {
			t.Fatalf("failed to read destination file: %v", err)
		}
		if string(content) != string(testContent) {
			t.Errorf("content mismatch: got %q, want %q", string(content), string(testContent))
		}

		info, err := os.Stat(dstPath)
		if err != nil {
			t.Fatalf("failed to stat destination file: %v", err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("incorrect permissions: got %o, want %o", info.Mode().Perm(), 0o755)
		}
	})

	t.Run("creates destination directory", func(t *testing.T) {
		tmpDir := t.TempDir()

		srcPath := filepath.Join(tmpDir, "source.txt")
		if err := os.WriteFile(srcPath, []byte("test"), 0o644); err != nil {
			t.Fatalf("failed to create source file: %v", err)
		}

		dstPath := filepath.Join(tmpDir, "nested", "dir", "dest.txt")
		if err := moveFile(srcPath, dstPath); err != nil {
			t.Fatalf("moveFile() error = %v", err)
		}

		if _, err := os.Stat(filepath.Dir(dstPath)); os.IsNotExist(err) {
			t.Error("destination directory was not created")
		}

		if _, err := os.Stat(dstPath); os.IsNotExist(err) {
			t.Error("destination file does not exist")
		}
	})

	t.Run("skips when destination exists (content-addressed no-op)", func(t *testing.T) {
		tmpDir := t.TempDir()

		srcPath := filepath.Join(tmpDir, "source.txt")
		if err := os.WriteFile(srcPath, []byte("new content"), 0o644); err != nil {
			t.Fatalf("failed to create source file: %v", err)
		}

		dstPath := filepath.Join(tmpDir, "dest.txt")
		existing := []byte("existing content")
		if err := os.WriteFile(dstPath, existing, 0o644); err != nil {
			t.Fatalf("failed to create destination file: %v", err)
		}

		if err := moveFile(srcPath, dstPath); err != nil {
			t.Fatalf("moveFile() error = %v", err)
		}

		// dst must be left intact (never removed); src cleaned up.
		content, err := os.ReadFile(dstPath)
		if err != nil {
			t.Fatalf("failed to read destination file: %v", err)
		}
		if string(content) != string(existing) {
			t.Errorf("existing dst was modified: got %q, want %q", string(content), string(existing))
		}
		if _, err := os.Stat(srcPath); !os.IsNotExist(err) {
			t.Error("source file still exists after skip")
		}
	})

	t.Run("concurrent moves to same dst never expose missing dst", func(t *testing.T) {
		tmpDir := t.TempDir()
		dstPath := filepath.Join(tmpDir, "dest.bin")

		const movers = 8
		var wg sync.WaitGroup

		// Reader loops, asserting dst is never observed missing once it first appears.
		stop := make(chan struct{})
		var appeared atomic.Bool
		readErr := make(chan error, 1)
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := os.Stat(dstPath); err == nil {
					appeared.Store(true)
				} else if appeared.Load() && os.IsNotExist(err) {
					select {
					case readErr <- errors.New("dst disappeared after appearing"):
					default:
					}
					return
				}
			}
		}()

		wg.Add(movers)
		for i := range movers {
			go func(i int) {
				defer wg.Done()
				srcPath := filepath.Join(tmpDir, fmt.Sprintf("src-%d.bin", i))
				if err := os.WriteFile(srcPath, []byte("payload"), 0o644); err != nil {
					return
				}
				_ = moveFile(srcPath, dstPath)
			}(i)
		}

		wg.Wait()
		close(stop)

		select {
		case err := <-readErr:
			t.Fatal(err)
		default:
		}

		if _, err := os.Stat(dstPath); err != nil {
			t.Fatalf("dst missing after concurrent moves: %v", err)
		}
	})

	t.Run("source file does not exist", func(t *testing.T) {
		tmpDir := t.TempDir()

		srcPath := filepath.Join(tmpDir, "nonexistent.txt")
		dstPath := filepath.Join(tmpDir, "dest.txt")

		err := moveFile(srcPath, dstPath)
		if err == nil {
			t.Error("expected error for nonexistent source file, got nil")
		}
	})
}

func TestCopyFileAtomic(t *testing.T) {
	t.Run("copies content and marks executable", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcPath := filepath.Join(tmpDir, "source.bin")
		payload := []byte("binary payload")
		if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
			t.Fatalf("failed to create source file: %v", err)
		}

		dstPath := filepath.Join(tmpDir, "dest.bin")
		if err := copyFileAtomic(srcPath, dstPath); err != nil {
			t.Fatalf("copyFileAtomic() error = %v", err)
		}

		content, err := os.ReadFile(dstPath)
		if err != nil {
			t.Fatalf("failed to read destination file: %v", err)
		}
		if string(content) != string(payload) {
			t.Errorf("content mismatch: got %q, want %q", string(content), string(payload))
		}

		info, err := os.Stat(dstPath)
		if err != nil {
			t.Fatalf("failed to stat destination file: %v", err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("incorrect permissions: got %o, want %o", info.Mode().Perm(), 0o755)
		}
	})

	t.Run("leaves no temp file behind on source error", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcPath := filepath.Join(tmpDir, "nonexistent.bin")
		dstPath := filepath.Join(tmpDir, "dest.bin")

		if err := copyFileAtomic(srcPath, dstPath); err == nil {
			t.Fatal("expected error for nonexistent source, got nil")
		}

		entries, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatalf("failed to read temp dir: %v", err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "move-") {
				t.Errorf("leftover temp file: %s", e.Name())
			}
		}
	})
}

func runMoveDir(t *testing.T, rootDir, src, dst string) error {
	t.Helper()
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	srcRel, err := filepath.Rel(root.Name(), src)
	if err != nil {
		return errors.Join(err, root.Close())
	}
	dstRel, err := filepath.Rel(root.Name(), dst)
	if err != nil {
		return errors.Join(err, root.Close())
	}
	moveErr := moveDir(root, srcRel, dstRel)
	return errors.Join(moveErr, root.Close())
}

func TestMoveDir(t *testing.T) {
	writeDir := func(t *testing.T, dir, marker string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(marker), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	t.Run("successful move", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcDir := filepath.Join(tmpDir, "src")
		writeDir(t, srcDir, "hello")

		dstDir := filepath.Join(tmpDir, "out", "dst")
		if err := runMoveDir(t, tmpDir, srcDir, dstDir); err != nil {
			t.Fatalf("moveDir() error = %v", err)
		}
		content, err := os.ReadFile(filepath.Join(dstDir, "f.txt"))
		if err != nil {
			t.Fatalf("read dst: %v", err)
		}
		if string(content) != "hello" {
			t.Errorf("content = %q, want hello", content)
		}
		if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
			t.Error("src still exists after move")
		}
	})

	t.Run("skips when destination exists (content-addressed no-op)", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcDir := filepath.Join(tmpDir, "src")
		writeDir(t, srcDir, "new")
		dstDir := filepath.Join(tmpDir, "dst")
		writeDir(t, dstDir, "existing")

		if err := runMoveDir(t, tmpDir, srcDir, dstDir); err != nil {
			t.Fatalf("moveDir() error = %v", err)
		}
		content, err := os.ReadFile(filepath.Join(dstDir, "f.txt"))
		if err != nil {
			t.Fatalf("read dst: %v", err)
		}
		if string(content) != "existing" {
			t.Errorf("existing dst modified: got %q, want existing", content)
		}
		if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
			t.Error("src still exists after skip")
		}
	})

	t.Run("concurrent moves to same dst never expose missing dst", func(t *testing.T) {
		tmpDir := t.TempDir()
		dstDir := filepath.Join(tmpDir, "dst")

		const movers = 8
		var wg sync.WaitGroup

		stop := make(chan struct{})
		var appeared atomic.Bool
		readErr := make(chan error, 1)
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := os.Stat(dstDir); err == nil {
					appeared.Store(true)
				} else if appeared.Load() && os.IsNotExist(err) {
					select {
					case readErr <- errors.New("dst disappeared after appearing"):
					default:
					}
					return
				}
			}
		}()

		wg.Add(movers)
		for i := range movers {
			go func(i int) {
				defer wg.Done()
				srcDir := filepath.Join(tmpDir, fmt.Sprintf("src-%d", i))
				if err := os.MkdirAll(srcDir, 0o755); err != nil {
					return
				}
				if err := os.WriteFile(filepath.Join(srcDir, "f.txt"), []byte("payload"), 0o644); err != nil {
					return
				}
				_ = runMoveDir(t, tmpDir, srcDir, dstDir)
			}(i)
		}

		wg.Wait()
		close(stop)

		select {
		case err := <-readErr:
			t.Fatal(err)
		default:
		}
		if _, err := os.Stat(dstDir); err != nil {
			t.Fatalf("dst missing after concurrent moves: %v", err)
		}
	})
}

func TestCopyDirAtomic(t *testing.T) {
	t.Run("copies tree into fresh dst", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcDir := filepath.Join(tmpDir, "src")
		if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "sub", "f.txt"), []byte("payload"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}

		dstDir := filepath.Join(tmpDir, "dst")
		if err := copyDirAtomic(srcDir, dstDir); err != nil {
			t.Fatalf("copyDirAtomic() error = %v", err)
		}
		content, err := os.ReadFile(filepath.Join(dstDir, "sub", "f.txt"))
		if err != nil {
			t.Fatalf("read dst: %v", err)
		}
		if string(content) != "payload" {
			t.Errorf("content = %q, want payload", content)
		}
	})

	t.Run("treats pre-existing dst as success", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcDir := filepath.Join(tmpDir, "src")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "f.txt"), []byte("new"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		dstDir := filepath.Join(tmpDir, "dst")
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			t.Fatalf("mkdir dst: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dstDir, "f.txt"), []byte("existing"), 0o644); err != nil {
			t.Fatalf("write dst: %v", err)
		}

		if err := copyDirAtomic(srcDir, dstDir); err != nil {
			t.Fatalf("copyDirAtomic() error = %v", err)
		}
		content, err := os.ReadFile(filepath.Join(dstDir, "f.txt"))
		if err != nil {
			t.Fatalf("read dst: %v", err)
		}
		if string(content) != "existing" {
			t.Errorf("existing dst modified: got %q, want existing", content)
		}
	})
}

func TestNewInstallContext(t *testing.T) {
	t.Run("timeout disabled means no deadline", func(t *testing.T) {
		t.Setenv("DATAMITSU_INSTALL_TIMEOUT", "0")

		ctx, cancel, sec := newInstallContext(context.Background())
		defer cancel()

		if _, ok := ctx.Deadline(); ok {
			t.Error("expected no deadline when install timeout is disabled (0)")
		}
		if sec != 0 {
			t.Errorf("timeoutSec = %d, want 0", sec)
		}
	})

	t.Run("positive timeout sets a deadline", func(t *testing.T) {
		t.Setenv("DATAMITSU_INSTALL_TIMEOUT", "120")

		ctx, cancel, sec := newInstallContext(context.Background())
		defer cancel()

		dl, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected a deadline for a positive install timeout")
		}
		if sec != 120 {
			t.Errorf("timeoutSec = %d, want 120", sec)
		}
		if remaining := time.Until(dl); remaining <= 0 || remaining > 120*time.Second {
			t.Errorf("unexpected deadline remaining: %v", remaining)
		}
	})
}

func TestWrapInstallTimeout(t *testing.T) {
	if got := wrapInstallTimeout(nil, 600); got != nil {
		t.Errorf("nil error should pass through, got %v", got)
	}

	other := errors.New("boom")
	if got := wrapInstallTimeout(other, 600); !errors.Is(got, other) {
		t.Errorf("non-timeout error should pass through unchanged, got %v", got)
	}

	timeoutErr := fmt.Errorf("download stalled: %w", context.DeadlineExceeded)
	got := wrapInstallTimeout(timeoutErr, 5)
	if got == nil || !strings.Contains(got.Error(), "installation timed out after 5s") {
		t.Errorf("expected a timeout message, got %v", got)
	}
	if !errors.Is(got, context.DeadlineExceeded) {
		t.Errorf("wrapped timeout should still match DeadlineExceeded, got %v", got)
	}
}

func TestDownloadFileContextTimeout(t *testing.T) {
	// The handler sends headers plus a partial chunk, then blocks until the
	// client's context is canceled — forcing the body read to time out
	// mid-download so we can assert the partial file is cleaned up.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial-payload"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	tmpDir := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := downloadFile(ctx, server.URL, tmpDir)
	if err == nil {
		t.Fatal("expected a timeout error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected context.DeadlineExceeded, got %v", err)
	}

	// The partial download must be removed — no leftover temp files leak.
	files, _ := os.ReadDir(tmpDir)
	if len(files) > 0 {
		t.Errorf("temp file not cleaned up after timeout: %v", files)
	}
}

// setFastRetries shrinks the backoff so retry tests run in microseconds.
func setFastRetries(t *testing.T) {
	t.Helper()
	origBase, origMax := httpretry.RetryBase, httpretry.RetryMax
	httpretry.RetryBase, httpretry.RetryMax = time.Millisecond, time.Millisecond
	t.Cleanup(func() { httpretry.RetryBase, httpretry.RetryMax = origBase, origMax })
}

func TestRetryableStatus(t *testing.T) {
	for _, c := range []int{500, 502, 503, 504, http.StatusRequestTimeout, http.StatusTooManyRequests} {
		if !retryableStatus(c) {
			t.Errorf("status %d should be retryable", c)
		}
	}
	for _, c := range []int{400, 401, 403, 404, 410} {
		if retryableStatus(c) {
			t.Errorf("status %d should not be retryable", c)
		}
	}
}

func TestDownloadAndVerify_RetriesTransientThenSucceeds(t *testing.T) {
	setFastRetries(t)
	content := []byte("retry me")
	sum := digest.SHA256Of(content)
	expected := sum.Hex()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable) // transient 503 -> retry
			return
		}
		_, _ = w.Write(content)
	}))
	defer server.Close()

	path, err := downloadAndVerifyWithName(context.Background(), server.URL, expected, t.TempDir(), "")
	if err != nil {
		t.Fatalf("expected success after retries, got %v", err)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("expected 3 attempts, got %d", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("downloaded file missing: %v", err)
	}
}

func TestDownloadAndVerify_HashMismatchNotRetried(t *testing.T) {
	setFastRetries(t)
	sum := digest.SHA256Of([]byte("the expected content"))
	expected := sum.Hex()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("a complete but wrong body")) // 200 OK, wrong hash -> permanent
	}))
	defer server.Close()

	if _, err := downloadAndVerifyWithName(context.Background(), server.URL, expected, t.TempDir(), ""); err == nil {
		t.Fatal("expected hash verification error")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("hash mismatch must not be retried, got %d attempts", got)
	}
}

func TestDownloadAndVerify_PermanentStatusNotRetried(t *testing.T) {
	setFastRetries(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound) // 404 -> permanent
	}))
	defer server.Close()

	if _, err := downloadAndVerifyWithName(context.Background(), server.URL, digest.SHA256Of([]byte("never served")).Hex(), t.TempDir(), ""); err == nil {
		t.Fatal("expected error for 404")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("404 must not be retried, got %d attempts", got)
	}
}

func TestDownloadAndVerify_GivesUpAfterMaxAttempts(t *testing.T) {
	setFastRetries(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway) // 502 -> always retryable
	}))
	defer server.Close()

	_, err := downloadAndVerifyWithName(context.Background(), server.URL, digest.SHA256Of([]byte("never served")).Hex(), t.TempDir(), "")
	if err == nil {
		t.Fatal("expected failure after exhausting retries")
	}
	if got := int(calls.Load()); got != downloadMaxAttempts {
		t.Errorf("expected %d attempts, got %d", downloadMaxAttempts, got)
	}
	if !strings.Contains(err.Error(), "attempts") {
		t.Errorf("error should mention attempt count: %v", err)
	}
}

func TestDownloadFileOfflineRefused(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("content"))
	}))
	defer server.Close()

	t.Setenv("DATAMITSU_OFFLINE", "1")
	_, err := downloadFile(context.Background(), server.URL, t.TempDir())
	if err == nil {
		t.Fatal("expected offline refusal, got nil")
	}
	if !strings.Contains(err.Error(), "DATAMITSU_OFFLINE") {
		t.Errorf("error %q should mention DATAMITSU_OFFLINE", err)
	}
	if !isPermanent(err) {
		t.Error("offline refusal must be permanent (no retry)")
	}
	if hits.Load() != 0 {
		t.Errorf("server hits = %d, want 0 under offline", hits.Load())
	}
}

// TestDownloadFileSlowStreamIsNotDeadlineKilled pins the no-flat-deadline
// contract: a download slower than any historical client budget keeps going
// as long as bytes flow (bounded only by the progress guard).
func TestDownloadFileSlowStreamIsNotDeadlineKilled(t *testing.T) {
	origWindow := httpx.DefaultStallWindow
	httpx.DefaultStallWindow = 300 * time.Millisecond
	t.Cleanup(func() { httpx.DefaultStallWindow = origWindow })

	payload := bytes.Repeat([]byte("y"), 10*1024)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		chunk := len(payload) / 10
		for i := 0; i < len(payload); i += chunk {
			_, _ = w.Write(payload[i:min(i+chunk, len(payload))])
			flusher.Flush()
			// Steady trickle: each gap is well under the stall window, but the
			// whole transfer takes several windows' worth of wall time.
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer server.Close()

	path, err := downloadFile(context.Background(), server.URL, t.TempDir())
	if err != nil {
		t.Fatalf("slow-but-moving download failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != len(payload) {
		t.Errorf("downloaded %d bytes, want %d", len(data), len(payload))
	}
}

// TestDownloadFileStallAborts pins the guard: a stream that stops delivering
// bytes fails with a clear stall error instead of hanging forever.
func TestDownloadFileStallAborts(t *testing.T) {
	origWindow := httpx.DefaultStallWindow
	httpx.DefaultStallWindow = 150 * time.Millisecond
	t.Cleanup(func() { httpx.DefaultStallWindow = origWindow })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("a trickle then silence"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()

	_, err := downloadFile(context.Background(), server.URL, t.TempDir())
	if err == nil {
		t.Fatal("expected stall failure, got nil")
	}
	if !strings.Contains(err.Error(), "stalled: no data received") {
		t.Errorf("error %q should describe the stall", err)
	}
}

// withLocalArtifactsBuild simulates a dev-link build (the ldflags injection) for
// the duration of a test, and restores the released-build default after.
func withLocalArtifactsBuild(t *testing.T) {
	t.Helper()
	orig := ldflags.LocalArtifacts
	ldflags.LocalArtifacts = "1"
	t.Cleanup(func() { ldflags.LocalArtifacts = orig })
}

// TestDownloadAndVerify_FileScheme covers the local-artifact source used by the
// development loop: a file:// URL is copied and then hash-verified on exactly the
// same path as a download, so the mandatory-SHA-256 policy is unaffected.
func TestDownloadAndVerify_FileScheme(t *testing.T) {
	setFastRetries(t)
	withLocalArtifactsBuild(t)
	content := []byte("locally built module")
	sum := digest.SHA256Of(content)
	expected := sum.Hex()

	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "module.wasm")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	t.Run("verified copy", func(t *testing.T) {
		// Offline must not block a local file — nothing leaves the machine.
		t.Setenv("DATAMITSU_OFFLINE", "1")
		got, err := DownloadAndVerifySHA256(context.Background(), "file://"+src, expected, t.TempDir(), "core", true)
		if err != nil {
			t.Fatalf("file:// source failed: %v", err)
		}
		data, readErr := os.ReadFile(got)
		if readErr != nil || !bytes.Equal(data, content) {
			t.Fatalf("copied content = %q (err %v), want %q", data, readErr, content)
		}
	})

	t.Run("wrong hash still rejected", func(t *testing.T) {
		_, err := DownloadAndVerifySHA256(context.Background(), "file://"+src, strings.Repeat("0", 64), t.TempDir(), "core", true)
		if err == nil {
			t.Fatal("a file:// source with the wrong hash must be rejected")
		}
	})

	t.Run("missing file is permanent", func(t *testing.T) {
		_, err := downloadFileInternal(context.Background(), "file://"+filepath.Join(srcDir, "absent.wasm"), t.TempDir(), "core", true)
		if err == nil {
			t.Fatal("expected an error for a missing local file")
		}
		if !isPermanent(err) {
			t.Error("a missing local file cannot fix itself on retry; must be permanent")
		}
	})

	t.Run("relative path rejected", func(t *testing.T) {
		if _, err := downloadFileInternal(context.Background(), "file://module.wasm", t.TempDir(), "core", true); err == nil {
			t.Fatal("expected a relative file:// path to be rejected")
		}
	})
}

// TestFileScheme_NotAllowedByDefault pins the opt-in: every caller that does not
// explicitly ask for local sources (apps, archives, JARs, verify) must reject a
// file:// URL outright rather than reading from the filesystem.
func TestFileScheme_NotAllowedByDefault(t *testing.T) {
	setFastRetries(t)
	withLocalArtifactsBuild(t)
	src := filepath.Join(t.TempDir(), "artifact.bin")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	sum := digest.SHA256Of([]byte("x"))
	hash := sum.Hex()

	t.Run("downloadFile", func(t *testing.T) {
		_, err := downloadFile(context.Background(), "file://"+src, t.TempDir())
		if err == nil {
			t.Fatal("file:// must be refused when the caller did not opt in")
		}
		if !strings.Contains(err.Error(), "file://") || !isPermanent(err) {
			t.Errorf("want a permanent file:// refusal, got %v (permanent=%v)", err, isPermanent(err))
		}
	})

	t.Run("DownloadAndVerifySHA256 with allowLocalFile=false", func(t *testing.T) {
		if _, err := DownloadAndVerifySHA256(context.Background(), "file://"+src, hash, t.TempDir(), "app", false); err == nil {
			t.Fatal("a correct hash must not buy a file:// read without opt-in")
		}
	})

	t.Run("DownloadAndVerifySHA256 with allowLocalFile=true", func(t *testing.T) {
		if _, err := DownloadAndVerifySHA256(context.Background(), "file://"+src, hash, t.TempDir(), "core", true); err != nil {
			t.Fatalf("opted-in caller should succeed: %v", err)
		}
	})
}

// TestFileScheme_RejectsADirectory guards against a config pointing at anything
// that is not a regular file. The FIFO half of that guard needs mkfifo and lives
// in download_fifo_test.go (unix only).
func TestFileScheme_RejectsADirectory(t *testing.T) {
	withLocalArtifactsBuild(t)

	_, err := copyLocalSource("file://"+t.TempDir(), t.TempDir())
	if err == nil {
		t.Fatal("a directory must be rejected")
	}
	if !isPermanent(err) {
		t.Error("rejection must be permanent")
	}
}

// TestFileScheme_SymlinkResolvesToRegularFile documents the deliberate choice:
// a symlink to a regular file is followed (dev setups symlink built artifacts),
// while the hash still decides whether the content is accepted.
func TestFileScheme_SymlinkResolvesToRegularFile(t *testing.T) {
	withLocalArtifactsBuild(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "target.wasm")
	if err := os.WriteFile(target, []byte("payload"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	link := filepath.Join(dir, "link.wasm")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot symlink here: %v", err)
	}

	got, err := copyLocalSource("file://"+link, t.TempDir())
	if err != nil {
		t.Fatalf("symlink to a regular file should be readable: %v", err)
	}
	data, err := os.ReadFile(got)
	if err != nil || string(data) != "payload" {
		t.Fatalf("copied content = %q (err %v), want %q", data, err, "payload")
	}
}

// TestFileScheme_HonoursSizeCeiling keeps the local path under the same limit as
// a download, so an oversized local file cannot fill the store.
func TestFileScheme_HonoursSizeCeiling(t *testing.T) {
	withLocalArtifactsBuild(t)
	origMax := maxLocalSourceSize
	maxLocalSourceSize = 8
	t.Cleanup(func() { maxLocalSourceSize = origMax })

	src := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(src, []byte("far more than eight bytes"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	destDir := t.TempDir()
	if _, err := copyLocalSource("file://"+src, destDir); err == nil {
		t.Fatal("an oversized local source must be rejected")
	}
	// The partial temp file must not be left behind.
	entries, err := os.ReadDir(destDir)
	if err != nil {
		t.Fatalf("read destDir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("temp file leaked after rejection: %v", entries)
	}
}

// TestFileScheme_DisabledInReleasedBuilds is the outer lock: without the
// dev-link ldflags injection, even the opted-in parser store cannot read a
// local artifact — the capability does not exist in a released binary.
func TestFileScheme_DisabledInReleasedBuilds(t *testing.T) {
	setFastRetries(t)
	if ldflags.LocalArtifacts != "" {
		t.Fatalf("test binary was built with LocalArtifacts=%q; the default must be off", ldflags.LocalArtifacts)
	}

	src := filepath.Join(t.TempDir(), "module.wasm")
	content := []byte("locally built module")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	sum := digest.SHA256Of(content)
	hash := sum.Hex()

	// A correct hash and an opted-in call site are both not enough.
	_, err := DownloadAndVerifySHA256(context.Background(), "file://"+src, hash, t.TempDir(), "core", true)
	if err == nil {
		t.Fatal("a released build must refuse file:// sources")
	}
	if !strings.Contains(err.Error(), "dev-link build") {
		t.Errorf("error should explain the build gate, got %v", err)
	}
	if !isPermanent(err) {
		t.Error("the refusal must be permanent (no retry)")
	}
}

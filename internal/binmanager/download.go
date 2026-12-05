package binmanager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/datamitsu/datamitsu/internal/digest"
	"github.com/datamitsu/datamitsu/internal/httpretry"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/datamitsu/datamitsu/internal/installstate"
	"github.com/datamitsu/datamitsu/internal/ldflags"
	"github.com/datamitsu/datamitsu/internal/trace"
	"github.com/datamitsu/datamitsu/internal/ui"
	"go.uber.org/zap"
)

// cntDownloads counts artifacts fetched and verified. On a warm store it must be
// zero — a non-zero count on a run that should have hit the store is the signal
// that something is re-downloading.
var cntDownloads = trace.NewCounter("install.artifacts_downloaded")

type installProgressReader struct {
	reader    io.Reader
	progress  func(int64, int64)
	completed int64
	total     int64
}

func (r *installProgressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.completed += int64(n)
	if r.progress != nil {
		r.progress(r.completed, r.total)
	}
	if err == io.EOF {
		return n, io.EOF
	}
	if err != nil {
		return n, fmt.Errorf("read installation download progress stream: %w", err)
	}
	return n, nil
}

// MaxBinarySize is the maximum allowed download size (500 MiB).
const MaxBinarySize = 500 * 1024 * 1024

// Download retry policy: flaky mirrors (e.g. unofficial-builds.nodejs.org) and
// transient TLS/connection blips fail individual attempts; a bounded retry with
// exponential backoff turns those into success instead of failing the whole
// build. The parent context (install timeout) still bounds total time. The
// classification and backoff schedule live in internal/httpretry, shared with
// the OCI blob pull path.
const downloadMaxAttempts = httpretry.DefaultMaxAttempts

// Thin aliases over the shared retry policy keep this file's call sites and
// the existing tests unchanged.
func permanent(err error) error            { return httpretry.Permanent(err) }
func isPermanent(err error) bool           { return httpretry.IsPermanent(err) }
func retryableStatus(code int) bool        { return httpretry.RetryableStatus(code) }
func retryDelay(attempt int) time.Duration { return httpretry.Delay(attempt) }

// httpClient downloads binaries on the shared hardened transport (proxy, dialer,
// TLS/response-header timeouts, and the HTTPS→HTTP downgrade-rejecting redirect
// guard). It has NO end-to-end deadline: a flat budget encodes a hidden
// "size/speed" assumption that kills large-but-healthy downloads on slow
// links (a 400 MiB archive on a 1 Mbps VPN needs ~55 minutes). Stalls are
// caught by the per-attempt progress guard in downloadFileInternal instead.
var httpClient = httpx.NewHardenedClient(0)

// fileScheme marks a local-file source. It exists for the development loop:
// pointing a config at a locally built artifact (a freshly compiled WASM parser
// module, say) instead of a published release, without weakening anything — the
// caller hashes and verifies a file: source exactly like a downloaded one, so
// the mandatory-SHA-256 policy holds unchanged. Only the transport differs.
//
// Two independent locks gate it, so a released binary has no reachable
// local-read path at all:
//
//  1. **Build**: ldflags.LocalArtifacts must be injected (only the dev-link
//     build does this). Released and ordinary `go build` binaries refuse
//     file: outright.
//  2. **Call site**: the caller must pass allowLocalFile. Only the parser store
//     does, so an app, archive or JAR declaration can never reach it.
const fileScheme = "file://"

// maxLocalSourceSize bounds a file:// read, mirroring MaxBinarySize. A variable
// so tests can shrink it without writing half a gigabyte.
var maxLocalSourceSize int64 = MaxBinarySize

// copyLocalSource materializes a file: URL as a temp file in destDir, mirroring
// what a download leaves behind so the shared verify/publish path is identical.
// Failures are permanent: a missing or unreadable local file will not fix itself
// on retry. Offline mode does not apply — nothing leaves the machine.
func copyLocalSource(url, destDir string) (string, error) {
	srcPath := strings.TrimPrefix(url, fileScheme)
	if !filepath.IsAbs(srcPath) {
		return "", permanent(fmt.Errorf("file:// source must be an absolute path, got %q", srcPath))
	}
	// Regular files only. A FIFO or character device (/dev/zero, /dev/stdin)
	// would either block forever or stream until the size ceiling — a hang or a
	// wasted 500 MiB, neither of which a build artifact ever is.
	//
	// The check has to happen twice. O_NONBLOCK keeps the open itself from
	// blocking on a FIFO with no writer (opening one is what blocks, so a
	// post-open check would never be reached), and the fstat on the resulting
	// descriptor — not on the path — is what actually decides, so swapping the
	// path after the open cannot slip a pipe past it.
	src, err := os.OpenFile(srcPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", permanent(fmt.Errorf("open local source: %w", err))
	}
	info, err := src.Stat()
	if err != nil {
		_ = src.Close()
		return "", permanent(fmt.Errorf("stat local source: %w", err))
	}
	if !info.Mode().IsRegular() {
		_ = src.Close()
		return "", permanent(fmt.Errorf("file:// source must be a regular file, got mode %s", info.Mode()))
	}
	defer func() {
		if closeErr := src.Close(); closeErr != nil {
			log.Warn("failed to close local source", zap.String("path", srcPath), zap.Error(closeErr))
		}
	}()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create temp directory: %w", err)
	}
	tmpFile, err := os.CreateTemp(destDir, "local-*")
	if err != nil {
		return "", fmt.Errorf("failed to create temporary file: %w", err)
	}
	tmpPath := tmpFile.Name()

	// Same size ceiling as a download: a local path is still untrusted input.
	written, copyErr := io.Copy(tmpFile, io.LimitReader(src, maxLocalSourceSize+1))
	closeErr := tmpFile.Close()
	if copyErr == nil && written > maxLocalSourceSize {
		copyErr = fmt.Errorf("local source exceeds max size of %d bytes", maxLocalSourceSize)
	}
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		if removeErr := os.Remove(tmpPath); removeErr != nil {
			log.Warn("failed to remove temp file after local copy error", zap.String("path", tmpPath), zap.Error(removeErr))
		}
		return "", permanent(fmt.Errorf("copy local source: %w", copyErr))
	}

	log.Debug("local source copied", zap.String("src", srcPath), zap.String("tmp", tmpPath))
	return tmpPath, nil
}

// displayName returns a human-friendly label for a download, falling back to
// the URL's last path segment when no explicit name is given.
func displayName(name, url string) string {
	if name != "" {
		return name
	}
	if i := strings.LastIndexByte(url, '/'); i >= 0 && i+1 < len(url) {
		return url[i+1:]
	}
	return url
}

func downloadFileInternal(ctx context.Context, url string, destDir string, name string, allowLocalFile bool, auth ...*httpx.RequestAuth) (string, error) {
	if strings.HasPrefix(url, fileScheme) {
		if !ldflags.LocalArtifactsEnabled() {
			return "", permanent(fmt.Errorf(
				"file:// sources are not supported by this build (%s); they exist only in a dev-link build",
				displayName(name, url)))
		}
		if !allowLocalFile {
			return "", permanent(fmt.Errorf("file:// sources are not allowed for %s", displayName(name, url)))
		}
		return copyLocalSource(url, destDir)
	}

	if err := httpx.GuardOffline("download of " + displayName(name, url)); err != nil {
		return "", permanent(err)
	}

	// Bound the transfer by PROGRESS, not by an end-to-end deadline: only a
	// connection that delivers zero bytes for the whole window is aborted
	// (and then retried by the caller's retry loop).
	guard, ctx := httpx.NewStallGuard(ctx, httpx.DefaultStallWindow)
	defer guard.Stop()
	if name != "" {
		log.Debug("downloading file", zap.String("url", url), zap.String("name", name))
	} else {
		log.Debug("downloading file", zap.String("url", url))
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create temp directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(destDir, "download-*")
	if err != nil {
		return "", fmt.Errorf("failed to create temporary file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		if err := tmpFile.Close(); err != nil {
			log.Warn("failed to close temp file", zap.String("path", tmpPath), zap.Error(err))
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		if removeErr := os.Remove(tmpPath); removeErr != nil {
			log.Warn("failed to remove temp file after request build error", zap.String("path", tmpPath), zap.Error(removeErr))
		}
		return "", fmt.Errorf("failed to build download request: %w", err)
	}

	client := httpClient
	if len(auth) > 0 && auth[0] != nil {
		client, err = httpx.WithAuth(httpClient, auth[0])
		if err != nil {
			_ = os.Remove(tmpPath)
			return "", permanent(err)
		}
		if err = auth[0].Apply(req); err != nil {
			_ = os.Remove(tmpPath)
			return "", permanent(err)
		}
	}
	installstate.Progress(ctx, installstate.PhaseDownload, -1, -1, "bytes")
	resp, err := client.Do(req)
	if err != nil {
		if removeErr := os.Remove(tmpPath); removeErr != nil {
			log.Warn("failed to remove temp file after download error", zap.String("path", tmpPath), zap.Error(removeErr))
		}
		return "", fmt.Errorf("failed to download file: %w", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Warn("failed to close response body", zap.Error(err))
		}
	}()

	if resp.StatusCode != http.StatusOK {
		if removeErr := os.Remove(tmpPath); removeErr != nil {
			log.Warn("failed to remove temp file after bad status", zap.String("path", tmpPath), zap.Error(removeErr))
		}
		statusErr := fmt.Errorf("bad status: %s", resp.Status)
		if retryableStatus(resp.StatusCode) {
			return "", httpretry.WithRetryAfter(statusErr, resp)
		}
		return "", permanent(statusErr)
	}

	if resp.ContentLength > MaxBinarySize {
		if removeErr := os.Remove(tmpPath); removeErr != nil {
			log.Warn("failed to remove temp file after size rejection", zap.String("path", tmpPath), zap.Error(removeErr))
		}
		return "", permanent(fmt.Errorf("file too large: Content-Length %d exceeds maximum %d bytes", resp.ContentLength, MaxBinarySize))
	}

	// LimitReader with MaxBinarySize+1 allows us to distinguish a file that is
	// exactly MaxBinarySize (written == MaxBinarySize, allowed) from one that
	// exceeds it (written > MaxBinarySize, rejected).
	limitedReader := guard.Reader(io.LimitReader(resp.Body, MaxBinarySize+1))
	progress := func(completed, total int64) {
		if total <= 0 {
			total = -1
		}
		installstate.Progress(ctx, installstate.PhaseDownload, completed, total, "bytes")
	}
	counted := &installProgressReader{completed: 0, reader: limitedReader, progress: progress, total: resp.ContentLength}

	// Route the transfer through the process-wide display: in an interactive
	// terminal this renders a progress bar in the shared container, in CI/pipe
	// it emits throttled percentage lines, and when no display is active it is
	// a transparent passthrough.
	reader := ui.Current().Download(displayName(name, url), resp.ContentLength, counted)
	defer func() {
		if err := reader.Close(); err != nil {
			log.Warn("failed to close progress reader", zap.Error(err))
		}
	}()

	written, err := io.Copy(tmpFile, reader)
	if err != nil {
		if removeErr := os.Remove(tmpPath); removeErr != nil {
			log.Warn("failed to remove temp file after write error", zap.String("path", tmpPath), zap.Error(removeErr))
		}
		if guard.Stalled() {
			return "", fmt.Errorf("download of %s stalled: no data received for %s", displayName(name, url), guard.Window())
		}
		return "", fmt.Errorf("failed to write file: %w", err)
	}

	if written > MaxBinarySize {
		if removeErr := os.Remove(tmpPath); removeErr != nil {
			log.Warn("failed to remove oversized temp file", zap.String("path", tmpPath), zap.Error(removeErr))
		}
		return "", permanent(fmt.Errorf("file too large: exceeded maximum %d bytes", MaxBinarySize))
	}

	log.Debug("file downloaded",
		zap.String("path", tmpPath),
		zap.Int64("size", written),
	)

	return tmpPath, nil
}

func downloadFile(ctx context.Context, url string, destDir string, auth ...*httpx.RequestAuth) (string, error) {
	return downloadFileInternal(ctx, url, destDir, "", false, auth...)
}

// downloadAndVerifyInternal downloads and hash-verifies a file, retrying
// transient download failures (network errors, 5xx) with exponential backoff. It
// stops early on a permanent error (4xx, oversized, hash mismatch) or once the
// parent context is done. The hash is verified after every successful download,
// so retries only re-fetch — they never weaken verification.
func downloadAndVerifyInternal(ctx context.Context, url string, expectedHash string, destDir string, name string, allowLocalFile bool, auth ...*httpx.RequestAuth) (string, error) {
	// Reject an unparsable pin before any network activity: an empty, malformed
	// or foreign-algorithm pin is a configuration error, not something to fetch
	// and then discover.
	pin, err := digest.ParseSHA256Loose(expectedHash)
	if err != nil {
		return "", fmt.Errorf("invalid pinned hash for %s: %w", name, err)
	}
	// Fetching and verifying are separate spans because they answer different
	// questions on a cold store: whether the run is bound by the network or by
	// hashing what it just pulled down.
	var lastErr error
	for attempt := 1; attempt <= downloadMaxAttempts; attempt++ {
		fetchSpan := trace.Start(trace.CatInstall, "artifact.fetch")
		tmpPath, err := downloadFileInternal(ctx, url, destDir, name, allowLocalFile, auth...)
		fetchSpan.EndWith(trace.A("name", name), trace.A("attempt", attempt))
		if err == nil {
			cntDownloads.Add(1)
			verifySpan := trace.Start(trace.CatInstall, "artifact.verify")
			installstate.Progress(ctx, "verify", -1, -1, "")
			vErr := pin.VerifyFile(tmpPath)
			verifySpan.EndWith(trace.A("name", name))
			if vErr != nil {
				if removeErr := removeDownloadedTemp(destDir, tmpPath); removeErr != nil {
					log.Warn("failed to remove temp file after hash verification failure", zap.String("path", tmpPath), zap.Error(removeErr))
				}
				// A complete body with the wrong hash is a genuine mismatch (wrong file
				// or stale hash), not a transient blip — re-downloading won't fix it. A
				// truncated transfer instead surfaces as a retryable io.Copy error before
				// the hash is ever checked.
				return "", fmt.Errorf("hash verification failed: %w", vErr)
			}
			log.Debug("file hash verified", zap.String("path", tmpPath))
			return tmpPath, nil
		}
		lastErr = err

		// Stop immediately on unfixable failures or once the parent context (e.g.
		// the install timeout) is cancelled — further attempts can't succeed.
		if ctx.Err() != nil || isPermanent(err) {
			return "", err
		}
		if attempt == downloadMaxAttempts {
			break
		}

		delay := retryDelay(attempt)
		// A server that names its own wait (Retry-After) is taken at its word,
		// up to the cap; beyond it the download is not worth sitting through.
		if asked, ok := errors.AsType[httpretry.RetryAfterError](err); ok && asked.RetryAfter() > 0 {
			if asked.RetryAfter() > httpretry.MaxRetryAfter {
				return "", fmt.Errorf("not retried, the server asks to wait %s: %w", asked.RetryAfter().Round(time.Second), err)
			}
			delay = asked.RetryAfter()
		}
		// The failed attempt's byte count is discarded; publish a fresh indeterminate
		// download state before waiting so lock observers do not report stale progress.
		installstate.Progress(ctx, installstate.PhaseDownload, -1, -1, "bytes")
		log.Warn("download failed, retrying",
			zap.String("url", url),
			zap.Int("attempt", attempt),
			zap.Int("maxAttempts", downloadMaxAttempts),
			zap.Duration("delay", delay),
			zap.Error(err),
		)
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("download cancelled: %w", ctx.Err())
		case <-time.After(delay):
		}
	}
	return "", fmt.Errorf("after %d attempts: %w", downloadMaxAttempts, lastErr)
}

func downloadAndVerifyWithName(ctx context.Context, url string, expectedHash string, destDir string, name string, auth ...*httpx.RequestAuth) (string, error) {
	return downloadAndVerifyInternal(ctx, url, expectedHash, destDir, name, false, auth...)
}

// DownloadAndVerifySHA256 downloads url into destDir (retrying transient
// failures with backoff) and verifies its SHA-256 hash, returning the path of
// the verified temp file. It is the minimal seam other store managers (e.g.
// parsermanager) reuse instead of re-implementing the hardened download+verify
// path. SHA-256 is enforced per the security policy; the caller is responsible
// for moving the verified file to its content-addressed location.
//
// allowLocalFile additionally accepts a `file://` URL, reading a local artifact
// instead of fetching one. The hash is still mandatory and verified identically,
// so this changes the transport, not the trust model; it exists for the
// build-locally development loop. Leave it false unless a store has a reason.
func DownloadAndVerifySHA256(ctx context.Context, url, expectedHash, destDir, name string, allowLocalFile bool, auth ...*httpx.RequestAuth) (string, error) {
	return downloadAndVerifyInternal(ctx, url, expectedHash, destDir, name, allowLocalFile, auth...)
}

func moveFile(src, dst string) (err error) {
	root, err := os.OpenRoot(filepath.Dir(src))
	if err != nil {
		return fmt.Errorf("open source directory for move: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	srcName := filepath.Base(src)
	dstName, err := filepath.Rel(root.Name(), dst)
	if err != nil {
		return fmt.Errorf("resolve destination for move: %w", err)
	}
	if err := root.MkdirAll(filepath.Dir(dstName), 0o755); err != nil {
		return fmt.Errorf("failed to create destination directory: %w", err)
	}

	// Content-addressed dst: if it already exists, the content is identical, so
	// skip the move entirely. This avoids ever removing a live dst (closes the
	// ENOENT window under concurrent installs of the same binary).
	if _, err := root.Stat(dstName); err == nil {
		_ = root.Remove(srcName)
		log.Debug("destination already exists, skipping move", zap.String("dst", dst))
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect move destination: %w", err)
	}

	if err := root.Chmod(srcName, 0o755); err != nil {
		return fmt.Errorf("failed to set executable permissions: %w", err)
	}

	// Rename keeps the published destination atomic; the fallback handles a cross-device source.
	if err := root.Rename(srcName, dstName); err != nil {
		if copyErr := copyFileAtomic(src, dst); copyErr != nil {
			return fmt.Errorf("rename failed: %w, and copy fallback failed: %w", err, copyErr)
		}
		_ = root.Remove(srcName)
	}

	log.Debug("file moved and permissions set", zap.String("dst", dst))
	return nil
}

func removeDownloadedTemp(destDir, path string) (err error) {
	root, err := os.OpenRoot(destDir)
	if err != nil {
		return fmt.Errorf("open download directory for cleanup: %w", err)
	}
	rel, err := filepath.Rel(root.Name(), path)
	if err != nil {
		return errors.Join(fmt.Errorf("resolve downloaded temp path: %w", err), root.Close())
	}
	removeErr := root.Remove(rel)
	return errors.Join(removeErr, root.Close())
}

func moveDir(root *os.Root, src, dst string) error {
	if err := root.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("failed to create destination parent directory: %w", err)
	}

	// Content-addressed dst: if it already exists, another install already placed
	// identical content there. Skip rather than RemoveAll-then-Rename, which would
	// briefly expose a missing dst to a concurrent reader.
	if _, err := root.Stat(dst); err == nil {
		_ = root.RemoveAll(src)
		log.Debug("destination directory already exists, skipping move", zap.String("dst", dst))
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect move destination: %w", err)
	}

	if err := root.Rename(src, dst); err != nil {
		// A concurrent move may have created dst between our check and Rename.
		if _, statErr := root.Stat(dst); statErr == nil {
			_ = root.RemoveAll(src)
			log.Debug("destination directory created concurrently, skipping move", zap.String("dst", dst))
			return nil
		}
		if copyErr := copyDirAtomicAt(root, src, dst); copyErr != nil {
			return fmt.Errorf("rename failed: %w, and copy fallback failed: %w", err, copyErr)
		}
		_ = root.RemoveAll(src)
	}

	log.Debug("directory moved", zap.String("dst", dst))
	return nil
}

func copyDirAtomicAt(root *os.Root, src, dst string) error {
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return fmt.Errorf("create temp dir for %q: %w", dst, err)
	}
	tmpDir := filepath.Join(filepath.Dir(dst), "move-"+hex.EncodeToString(id[:]))
	if err := root.Mkdir(tmpDir, 0o700); err != nil {
		return fmt.Errorf("create temp dir for %q: %w", dst, err)
	}
	defer func() { _ = root.RemoveAll(tmpDir) }()
	staged := filepath.Join(tmpDir, "staged")
	if err := copyDirAt(root, src, staged); err != nil {
		return err
	}
	if err := root.Rename(staged, dst); err != nil {
		if _, statErr := root.Stat(dst); statErr == nil {
			return nil
		}
		return fmt.Errorf("rename %q to %q: %w", staged, dst, err)
	}
	return nil
}

func copyDirAt(root *os.Root, src, dst string) error {
	if err := root.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("create dir %q: %w", dst, err)
	}
	entries, err := fs.ReadDir(root.FS(), src)
	if err != nil {
		return fmt.Errorf("read dir %q: %w", src, err)
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			target, err := root.Readlink(srcPath)
			if err != nil {
				return fmt.Errorf("read symlink %q: %w", srcPath, err)
			}
			if err := root.Symlink(target, dstPath); err != nil {
				return fmt.Errorf("create symlink %q: %w", dstPath, err)
			}
		case entry.IsDir():
			if err := copyDirAt(root, srcPath, dstPath); err != nil {
				return err
			}
		default:
			if err := copyFileAt(root, srcPath, dstPath); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFileAt(root *os.Root, src, dst string) (retErr error) {
	srcInfo, err := root.Stat(src)
	if err != nil {
		return fmt.Errorf("stat %q: %w", src, err)
	}
	srcFile, err := root.Open(src)
	if err != nil {
		return fmt.Errorf("open %q: %w", src, err)
	}
	defer func() {
		if closeErr := srcFile.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	dstFile, err := root.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, srcInfo.Mode())
	if err != nil {
		return fmt.Errorf("open %q for writing: %w", dst, err)
	}
	defer func() {
		if closeErr := dstFile.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	if _, err := io.Copy(dstFile, srcFile); err != nil {
		return fmt.Errorf("copy %q to %q: %w", src, dst, err)
	}
	return nil
}

func copyFileAtomicAt(root *os.Root, src, dst string) (retErr error) {
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return fmt.Errorf("create temp file for %q: %w", dst, err)
	}
	tmpName := filepath.Join(filepath.Dir(dst), "move-"+hex.EncodeToString(id[:]))
	tmp, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create temp file for %q: %w", dst, err)
	}
	defer func() {
		if cleanupErr := root.Remove(tmpName); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
			retErr = errors.Join(retErr, cleanupErr)
		}
	}()
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %q: %w", tmpName, err)
	}
	if err := copyFileAt(root, src, tmpName); err != nil {
		return err
	}
	if err := root.Chmod(tmpName, 0o755); err != nil {
		return fmt.Errorf("chmod %q: %w", tmpName, err)
	}
	if err := root.Rename(tmpName, dst); err != nil {
		if _, statErr := root.Stat(dst); statErr == nil {
			return nil
		}
		return fmt.Errorf("rename %q to %q: %w", tmpName, dst, err)
	}
	return nil
}

func openCopyRoot(src, dst string) (*os.Root, string, string, error) {
	root, err := os.OpenRoot(filepath.Dir(src))
	if err != nil {
		return nil, "", "", fmt.Errorf("open source directory for copy: %w", err)
	}
	srcName, err := filepath.Rel(root.Name(), src)
	if err != nil {
		return nil, "", "", errors.Join(fmt.Errorf("resolve copy source: %w", err), root.Close())
	}
	dstName, err := filepath.Rel(root.Name(), dst)
	if err != nil {
		return nil, "", "", errors.Join(fmt.Errorf("resolve copy destination: %w", err), root.Close())
	}
	return root, srcName, dstName, nil
}

func copyDirAtomic(src, dst string) (retErr error) {
	root, srcName, dstName, err := openCopyRoot(src, dst)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return copyDirAtomicAt(root, srcName, dstName)
}

func copyDir(src, dst string) (retErr error) {
	root, srcName, dstName, err := openCopyRoot(src, dst)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return copyDirAt(root, srcName, dstName)
}

func copyFile(src, dst string) (retErr error) {
	root, srcName, dstName, err := openCopyRoot(src, dst)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return copyFileAt(root, srcName, dstName)
}

func copyFileAtomic(src, dst string) (retErr error) {
	root, srcName, dstName, err := openCopyRoot(src, dst)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return copyFileAtomicAt(root, srcName, dstName)
}

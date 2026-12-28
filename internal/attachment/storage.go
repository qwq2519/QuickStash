package attachment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	managedNamePrefixBytes = 4 // 8 hex chars
	maxSanitizedStemRunes  = 80
)

type copiedFile struct {
	relPath      string
	absPath      string
	originalName string
	mimeType     string
	fileSize     int64
}

// copyFileToManaged atomically copies a single source file into QuickStashData/files/YYYY/MM/
// using a human-readable, collision-resistant filename. Both source and destination file handles
// are closed before returning so Windows never retains locks on source or managed folders.
func copyFileToManaged(ctx context.Context, srcPath, dataDir, filesDir string, now time.Time) (copiedFile, error) {
	if err := ctx.Err(); err != nil {
		return copiedFile{}, err
	}
	cleanedSrc := strings.TrimSpace(srcPath)
	if cleanedSrc == "" {
		return copiedFile{}, fmt.Errorf("%w: empty source path", ErrInvalidFile)
	}

	src, err := os.Open(cleanedSrc)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return copiedFile{}, fmt.Errorf("%w: %q does not exist", ErrInvalidFile, cleanedSrc)
		}
		return copiedFile{}, fmt.Errorf("open source attachment %q: %w", cleanedSrc, err)
	}
	defer src.Close()

	info, err := src.Stat()
	if err != nil {
		return copiedFile{}, fmt.Errorf("stat source attachment %q: %w", cleanedSrc, err)
	}
	if !info.Mode().IsRegular() {
		return copiedFile{}, fmt.Errorf("%w: %q is not a regular file", ErrInvalidFile, cleanedSrc)
	}

	// TODO(config): enforce optional user-configurable MaxFileBytes limit here.

	originalName := filepath.Base(cleanedSrc)
	targetDir := filepath.Join(filesDir, now.Format("2006"), now.Format("01"))
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return copiedFile{}, fmt.Errorf("create attachment dir %q: %w", targetDir, err)
	}

	storedName, err := buildManagedFileName(originalName)
	if err != nil {
		return copiedFile{}, fmt.Errorf("generate attachment filename: %w", err)
	}
	dstPath := filepath.Join(targetDir, storedName)

	written, sniffBuf, err := writeTempAndRename(ctx, src, targetDir, dstPath)
	if err != nil {
		return copiedFile{}, err
	}

	relNative, err := filepath.Rel(dataDir, dstPath)
	if err != nil {
		_ = os.Remove(dstPath)
		return copiedFile{}, fmt.Errorf("compute attachment relative path: %w", err)
	}

	return copiedFile{
		relPath:      filepath.ToSlash(relNative),
		absPath:      dstPath,
		originalName: originalName,
		mimeType:     detectAttachmentMIME(originalName, sniffBuf),
		fileSize:     written,
	}, nil
}

// writeTempAndRename streams r into a temp file inside targetDir, syncs and closes the handle,
// and atomically renames it to dstPath. Returns bytes written and the leading 512 bytes for MIME sniffing.
func writeTempAndRename(ctx context.Context, r io.Reader, targetDir, dstPath string) (int64, []byte, error) {
	tmp, err := os.CreateTemp(targetDir, "att-*.tmp")
	if err != nil {
		return 0, nil, fmt.Errorf("create temp attachment file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	cr := contextReader{ctx: ctx, r: r}
	var sniff [512]byte
	sniffN, readErr := io.ReadFull(cr, sniff[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		_ = tmp.Close()
		if errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) {
			return 0, nil, readErr
		}
		return 0, nil, fmt.Errorf("read source attachment header: %w", readErr)
	}

	var written int64
	if sniffN > 0 {
		n, err := tmp.Write(sniff[:sniffN])
		written += int64(n)
		if err != nil {
			_ = tmp.Close()
			return 0, nil, fmt.Errorf("write attachment header: %w", err)
		}
	}

	if readErr == nil {
		restN, err := io.Copy(tmp, cr)
		written += restN
		if err != nil {
			_ = tmp.Close()
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return 0, nil, err
			}
			return 0, nil, fmt.Errorf("copy attachment bytes: %w", err)
		}
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return 0, nil, fmt.Errorf("sync temp attachment file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, nil, fmt.Errorf("close temp attachment file: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return 0, nil, fmt.Errorf("commit attachment file: %w", err)
	}
	cleanup = false
	return written, sniff[:sniffN], nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// resolveManagedPath converts a stored rel_path (relative to dataDir) into an absolute path
// and guarantees it stays strictly inside filesDir without symlink escape.
func resolveManagedPath(dataDir, filesDir, relPath string) (string, error) {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, `\:`+"\x00") {
		return "", fmt.Errorf("%w: %q", ErrPathOutsideRoot, relPath)
	}

	segments := strings.Split(trimmed, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: %q", ErrPathOutsideRoot, relPath)
		}
	}

	baseFiles := resolveExistingDir(filesDir)
	baseData := resolveExistingDir(dataDir)
	candidate := filepath.Join(baseData, filepath.Join(segments...))
	if !isWithinDir(baseFiles, candidate) {
		return "", fmt.Errorf("%w: %q", ErrPathOutsideRoot, relPath)
	}

	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		if !isWithinDir(baseFiles, resolved) {
			return "", fmt.Errorf("%w: symlink escape %q", ErrPathOutsideRoot, relPath)
		}
		return resolved, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return candidate, nil
}

// removeManagedFile deletes a single managed attachment file inside filesDir and best-effort
// prunes empty parent YYYY/MM directories without ever removing filesDir itself.
func removeManagedFile(dataDir, filesDir, relPath string) (bool, int64) {
	absPath, err := resolveManagedPath(dataDir, filesDir, relPath)
	if err != nil {
		return false, 0
	}

	var size int64
	if info, err := os.Stat(absPath); err == nil && info.Mode().IsRegular() {
		size = info.Size()
	}

	if err := os.Remove(absPath); err != nil {
		return false, 0
	}

	pruneEmptyParents(filepath.Dir(absPath), resolveExistingDir(filesDir))
	return true, size
}

// scanDiskOrphans walks filesDir and returns regular files whose DataDir-relative path
// is not present in referenced (including leftover temp files).
func scanDiskOrphans(ctx context.Context, dataDir, filesDir string, referenced map[string]struct{}) ([]OrphanFile, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if _, err := os.Stat(filesDir); errors.Is(err, fs.ErrNotExist) {
		return []OrphanFile{}, 0, nil
	} else if err != nil {
		return nil, 0, fmt.Errorf("stat files dir: %w", err)
	}

	baseData := resolveExistingDir(dataDir)
	baseFiles := resolveExistingDir(filesDir)

	orphans := []OrphanFile{}
	var totalBytes int64

	err := filepath.WalkDir(baseFiles, func(path string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		relNative, err := filepath.Rel(baseData, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(relNative)
		if _, ok := referenced[relSlash]; ok {
			return nil
		}

		orphans = append(orphans, OrphanFile{
			RelPath:  relSlash,
			FileSize: info.Size(),
			ModTime:  info.ModTime().Unix(),
		})
		totalBytes += info.Size()
		return nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("scan managed files dir: %w", err)
	}

	slices.SortFunc(orphans, func(a, b OrphanFile) int {
		return strings.Compare(a.RelPath, b.RelPath)
	})
	return orphans, totalBytes, nil
}

// --- Filename & Path Helpers ---

func buildManagedFileName(originalName string) (string, error) {
	buf := make([]byte, managedNamePrefixBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	prefix := hex.EncodeToString(buf)
	return prefix + "_" + sanitizeFileName(originalName), nil
}

// sanitizeFileName removes Windows-reserved path characters and trims overly long stems
// while keeping human-readable names and preserving the original file extension.
func sanitizeFileName(original string) string {
	base := filepath.Base(strings.TrimSpace(original))
	rawExt := filepath.Ext(base)
	ext := sanitizeToken(strings.TrimPrefix(rawExt, "."))
	if ext != "" && len(ext) <= 15 {
		ext = "." + ext
	} else {
		ext = ""
	}
	stem := strings.TrimSuffix(base, rawExt)
	stem = sanitizeToken(stem)
	stem = truncateRunes(stem, maxSanitizedStemRunes)
	if stem == "" {
		stem = "file"
	}
	return stem + ext
}

func sanitizeToken(raw string) string {
	var sb strings.Builder
	for _, r := range raw {
		switch {
		case r < 0x20 || unicode.IsControl(r):
			continue
		case strings.ContainsRune(`<>:"/\|?*`, r):
			sb.WriteByte('_')
		default:
			sb.WriteRune(r)
		}
	}
	return strings.Trim(sb.String(), " .")
}

func truncateRunes(s string, maxRunes int) string {
	var count int
	for i := range s {
		if count == maxRunes {
			return strings.TrimRight(s[:i], " .")
		}
		count++
	}
	return s
}

func detectAttachmentMIME(originalName string, head []byte) string {
	if ext := strings.ToLower(filepath.Ext(originalName)); ext != "" {
		if byExt := mime.TypeByExtension(ext); byExt != "" {
			// Strip optional charset suffix to store concise canonical MIME types.
			if base, _, ok := strings.Cut(byExt, ";"); ok {
				return strings.TrimSpace(base)
			}
			return strings.TrimSpace(byExt)
		}
	}
	if len(head) == 0 {
		return "application/octet-stream"
	}
	detected := http.DetectContentType(head)
	if base, _, ok := strings.Cut(detected, ";"); ok {
		return strings.TrimSpace(base)
	}
	return strings.TrimSpace(detected)
}

func pruneEmptyParents(dir, stopAt string) {
	cur := filepath.Clean(dir)
	stop := filepath.Clean(stopAt)
	for cur != stop && isWithinDir(stop, cur) {
		if err := os.Remove(cur); err != nil {
			return
		}
		cur = filepath.Dir(cur)
	}
}

func resolveExistingDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return filepath.Clean(abs)
}

func isWithinDir(baseDir, targetPath string) bool {
	rel, err := filepath.Rel(baseDir, targetPath)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

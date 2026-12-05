package cmd

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/YuujiKamura/deckpilot/pipe"
)

const previewUsage = `Usage: deckpilot preview <session> [options] <file_or_clear>
       deckpilot preview <session> [options] --url <http(s)://...>

Preview a local image (.png/.jpg/.jpeg/.bmp/.webp) or PDF page inside a Ghostty
WinUI3 tab slot via SET_TAB_IMAGE, or a live web page (WebView2: click, scroll,
turn slides) via SET_TAB_WEB. Use pages that need no sign-in, e.g. a Google
Slides deck published to the web (.../pub or .../embed) or shared as "anyone
with the link" (.../preview). Google does not allow signing in from embedded
browsers. Close a preview with its X button or "deckpilot preview <session> clear".

Options:
  --tab <T>            Target tab selector (default: active tab; index, 001, t_001, or id=t_001)
  --edge <right|bottom> Slot edge (default: right)
  --size <N|auto>      Slot width/height in DIP, capped at 55% of window (default: 560)
  --page <N>           1-based PDF page number (omit to render all pages up to 20, scrollable)
  --caption <TEXT>     Caption header text (defaults to filename, or the URL for --url;
                       pass --caption="" for none)
  --url <URL>          Show this http:// or https:// page instead of a file
`

const maxPreviewPDFPages = 20

type previewOptions struct {
	session    string
	tab        string
	edge       string
	size       string
	page       int
	pageSet    bool
	caption    string
	captionSet bool
	target     string
	clear      bool
	url        string
	urlSet     bool
}

// Package-level seams for deterministic unit tests.
var (
	previewDiscover     = pipe.Discover
	previewActiveTab    = pipe.ActiveTabIndex
	previewSetTabImage  = pipe.SetTabImage
	previewClearImage   = pipe.ClearTabImage
	previewSetTabWeb    = pipe.SetTabWeb
	previewRenderPDF    = renderPDFPageToPNG
	previewRenderPDFAll = renderPDFAllPagesToPNG
	previewPythonBinary = resolvePyMuPDFPython
)

// Preview dispatches `deckpilot preview ...`.
func Preview(args []string) {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Print(previewUsage)
		return
	}
	if err := previewCommand(args); err != nil {
		fmt.Fprintln(os.Stderr, "preview:", err)
		os.Exit(1)
	}
}

func parsePreviewArgs(args []string) (previewOptions, error) {
	opts := previewOptions{
		edge: "right",
		size: "560",
		page: 1,
	}
	if len(args) < 2 {
		return opts, fmt.Errorf("session and <file_or_clear> required\n\n%s", previewUsage)
	}
	opts.session = strings.TrimSpace(args[0])
	if opts.session == "" {
		return opts, fmt.Errorf("session name cannot be empty")
	}

	var positionals []string
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch {
		case arg == "--tab":
			if i+1 >= len(rest) {
				return opts, fmt.Errorf("--tab requires %s", tabSelectorHelp)
			}
			i++
			opts.tab = rest[i]
		case strings.HasPrefix(arg, "--tab="):
			opts.tab = strings.TrimPrefix(arg, "--tab=")
		case arg == "--edge":
			if i+1 >= len(rest) {
				return opts, fmt.Errorf("--edge requires right or bottom")
			}
			i++
			opts.edge = rest[i]
		case strings.HasPrefix(arg, "--edge="):
			opts.edge = strings.TrimPrefix(arg, "--edge=")
		case arg == "--size":
			if i+1 >= len(rest) {
				return opts, fmt.Errorf("--size requires a DIP integer or auto")
			}
			i++
			opts.size = rest[i]
		case strings.HasPrefix(arg, "--size="):
			opts.size = strings.TrimPrefix(arg, "--size=")
		case arg == "--page":
			if i+1 >= len(rest) {
				return opts, fmt.Errorf("--page requires a positive integer")
			}
			i++
			n, err := strconv.Atoi(rest[i])
			if err != nil || n < 1 {
				return opts, fmt.Errorf("invalid --page %q (must be >= 1)", rest[i])
			}
			opts.page = n
			opts.pageSet = true
		case strings.HasPrefix(arg, "--page="):
			raw := strings.TrimPrefix(arg, "--page=")
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return opts, fmt.Errorf("invalid --page %q (must be >= 1)", raw)
			}
			opts.page = n
			opts.pageSet = true
		case arg == "--caption":
			if i+1 >= len(rest) {
				return opts, fmt.Errorf("--caption requires text")
			}
			i++
			opts.caption = rest[i]
			opts.captionSet = true
		case strings.HasPrefix(arg, "--caption="):
			opts.caption = strings.TrimPrefix(arg, "--caption=")
			opts.captionSet = true
		case arg == "--url":
			if i+1 >= len(rest) {
				return opts, fmt.Errorf("--url requires an http:// or https:// URL")
			}
			i++
			opts.url = strings.TrimSpace(rest[i])
			opts.urlSet = true
		case strings.HasPrefix(arg, "--url="):
			opts.url = strings.TrimSpace(strings.TrimPrefix(arg, "--url="))
			opts.urlSet = true
		case arg == "--":
			positionals = append(positionals, rest[i+1:]...)
			i = len(rest)
		case strings.HasPrefix(arg, "-"):
			return opts, fmt.Errorf("unknown flag %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if opts.urlSet {
		if len(positionals) != 0 {
			return opts, fmt.Errorf("--url cannot be combined with a <file_or_clear> argument")
		}
		if opts.pageSet {
			return opts, fmt.Errorf("--page only applies to PDF files, not --url")
		}
		if err := pipe.ValidateWebURL(opts.url); err != nil {
			return opts, err
		}
	} else if len(positionals) != 1 {
		return opts, fmt.Errorf("expected exactly one <file_or_clear> argument, got %d", len(positionals))
	}

	opts.edge = strings.ToLower(strings.TrimSpace(opts.edge))
	if opts.edge != "right" && opts.edge != "bottom" {
		return opts, fmt.Errorf("invalid --edge %q (want right or bottom)", opts.edge)
	}

	opts.size = strings.ToLower(strings.TrimSpace(opts.size))
	if opts.size != "auto" {
		n, err := strconv.Atoi(opts.size)
		if err != nil || n < 0 {
			return opts, fmt.Errorf("invalid --size %q (want non-negative integer or auto)", opts.size)
		}
	}

	if opts.tab != "" {
		sel, ok := cliTabSelector(opts.tab)
		if !ok {
			return opts, fmt.Errorf("invalid --tab %q (want %s)", opts.tab, tabSelectorHelp)
		}
		// Ghostty SET_TAB_IMAGE accepts 0-based index or id=t_NNN directly.
		if strings.HasPrefix(sel, "display=") {
			sel = "id=" + strings.TrimPrefix(sel, "display=")
		}
		opts.tab = sel
	}

	if opts.urlSet {
		opts.target = opts.url
		opts.clear = opts.size == "0"
		return opts, nil
	}

	opts.target = strings.TrimSpace(positionals[0])
	if opts.target == "" {
		return opts, fmt.Errorf("<file_or_clear> cannot be empty")
	}
	if strings.EqualFold(opts.target, "clear") || opts.size == "0" {
		opts.clear = true
	}
	return opts, nil
}

func previewCommand(args []string) error {
	opts, err := parsePreviewArgs(args)
	if err != nil {
		return err
	}

	pipePath, err := resolvePreviewPipe(opts.session)
	if err != nil {
		return err
	}

	tab := opts.tab
	if tab == "" {
		if active, err := previewActiveTab(pipePath); err == nil && active != "" {
			tab = active
		} else {
			tab = "0"
		}
	}

	if opts.clear {
		resp, err := previewClearImage(pipePath, tab, opts.edge)
		if err != nil {
			return err
		}
		fmt.Printf("preview: cleared %s tab=%s edge=%s (%s)\n", opts.session, tab, opts.edge, resp)
		return nil
	}

	if opts.urlSet {
		resp, err := previewSetTabWeb(pipePath, tab, opts.edge, opts.size, opts.url, opts.caption)
		if err != nil {
			return err
		}
		fmt.Printf("preview: %s tab=%s edge=%s size=%s url=%s (%s)\n", opts.session, tab, opts.edge, opts.size, opts.url, resp)
		return nil
	}

	absPath, err := normalizeLocalPreviewPath(opts.target)
	if err != nil {
		return err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Errorf("file not found: %s (%w)", absPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("path is a directory, not a file: %s", absPath)
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	imagePath := absPath
	caption := opts.caption
	base := filepath.Base(absPath)

	switch ext {
	case ".png", ".jpg", ".jpeg", ".bmp", ".webp":
		if !opts.captionSet {
			caption = base
		}
	case ".pdf":
		if opts.pageSet {
			renderedPNG, totalPages, err := previewRenderPDF(absPath, opts.page)
			if err != nil {
				return fmt.Errorf("render pdf page %d: %w", opts.page, err)
			}
			imagePath = renderedPNG
			if !opts.captionSet {
				if totalPages > 0 {
					caption = fmt.Sprintf("%s (p.%d/%d)", base, opts.page, totalPages)
				} else {
					caption = fmt.Sprintf("%s (p.%d)", base, opts.page)
				}
			}
		} else {
			renderedPNGs, totalPages, err := previewRenderPDFAll(absPath, maxPreviewPDFPages)
			if err != nil {
				return fmt.Errorf("render pdf pages: %w", err)
			}
			if len(renderedPNGs) == 0 {
				return fmt.Errorf("pdf rendered 0 pages: %s", absPath)
			}
			imagePath = strings.Join(renderedPNGs, "\n")
			if !opts.captionSet {
				if len(renderedPNGs) == 1 {
					caption = base
				} else if totalPages > len(renderedPNGs) {
					caption = fmt.Sprintf("%s (%d/%d pages)", base, len(renderedPNGs), totalPages)
				} else {
					caption = fmt.Sprintf("%s (%d pages)", base, len(renderedPNGs))
				}
			}
		}
	default:
		return fmt.Errorf("unsupported file extension %q (supported: .png, .jpg, .jpeg, .bmp, .webp, .pdf)", ext)
	}

	resp, err := previewSetTabImage(pipePath, tab, opts.edge, opts.size, imagePath, caption)
	if err != nil {
		return err
	}
	pageCount := strings.Count(imagePath, "\n") + 1
	if pageCount > 1 {
		fmt.Printf("preview: %s tab=%s edge=%s size=%s pages=%d (%s)\n", opts.session, tab, opts.edge, opts.size, pageCount, resp)
	} else {
		fmt.Printf("preview: %s tab=%s edge=%s size=%s image=%s (%s)\n", opts.session, tab, opts.edge, opts.size, imagePath, resp)
	}
	return nil
}

func resolvePreviewPipe(session string) (string, error) {
	if strings.HasPrefix(session, `\\.\pipe\`) {
		return session, nil
	}
	sessions, err := previewDiscover()
	if err != nil {
		return "", fmt.Errorf("discover sessions: %w", err)
	}
	for _, s := range sessions {
		if s.Name == session || fmt.Sprintf("ghostty-%d", s.PID) == session {
			if s.PipePath == "" {
				return "", fmt.Errorf("session %q has no named pipe (runtime=%s)", session, s.AppRuntime)
			}
			return s.PipePath, nil
		}
	}
	return "", fmt.Errorf("session %q not found (run 'deckpilot list' to inspect active sessions)", session)
}

// normalizeLocalPreviewPath converts MSYS/Git-Bash `/c/...` paths to Windows
// `C:\...` paths and rejects remote URIs / UNC paths before resolving Abs.
func normalizeLocalPreviewPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("file path cannot be empty")
	}
	lower := strings.ToLower(s)
	for _, scheme := range []string{"http:", "https:", "file:", "ftp:", "ms-appx:", "data:"} {
		if strings.HasPrefix(lower, scheme) {
			return "", fmt.Errorf("URI schemes are not allowed for preview: %q", raw)
		}
	}
	if strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `//`) {
		return "", fmt.Errorf("UNC network paths are not allowed for preview: %q", raw)
	}
	// Convert Git Bash /c/work/... -> C:\work\...
	if len(s) >= 3 && s[0] == '/' && ((s[1] >= 'a' && s[1] <= 'z') || (s[1] >= 'A' && s[1] <= 'Z')) && s[2] == '/' {
		s = strings.ToUpper(s[1:2]) + ":" + filepath.FromSlash(s[2:])
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", raw, err)
	}
	abs = filepath.Clean(abs)
	if strings.HasPrefix(abs, `\\`) {
		return "", fmt.Errorf("UNC network paths are not allowed for preview: %q", abs)
	}
	return abs, nil
}

// resolvePyMuPDFPython locates the local Python 3.13 interpreter (where PyMuPDF/fitz
// is installed), falling back to python/python3 on PATH.
func resolvePyMuPDFPython() string {
	if p := os.Getenv("DECKPILOT_PYTHON"); p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, "AppData", "Local", "Programs", "Python", "Python313", "python.exe")
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	if p, err := exec.LookPath("python"); err == nil {
		return p
	}
	if p, err := exec.LookPath("python3"); err == nil {
		return p
	}
	return "python"
}

const pdfRenderScript = `
import sys
import fitz

pdf_path = sys.argv[1]
out_png = sys.argv[2]
page_num = int(sys.argv[3])

doc = fitz.open(pdf_path)
total = len(doc)
if total == 0:
    sys.stderr.write("pdf has 0 pages\n")
    sys.exit(2)
if page_num < 1 or page_num > total:
    sys.stderr.write(f"page {page_num} out of range (1..{total})\n")
    sys.exit(2)

page = doc[page_num - 1]
rect = page.rect
max_dim = max(rect.width, rect.height, 1.0)
scale = min(2.0, 2400.0 / max_dim)
pix = page.get_pixmap(matrix=fitz.Matrix(scale, scale), alpha=False)
pix.save(out_png)
print(f"OK|{total}|{pix.width}|{pix.height}")
`

func renderPDFPageToPNG(pdfPath string, page int) (string, int, error) {
	if page < 1 {
		return "", 0, fmt.Errorf("page must be >= 1")
	}
	outDir := filepath.Join(os.TempDir(), "deckpilot-preview")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", 0, fmt.Errorf("create temp preview dir: %w", err)
	}
	sweepOldPreviews(outDir, 24*time.Hour)

	stem := strings.TrimSuffix(filepath.Base(pdfPath), filepath.Ext(pdfPath))
	safeStem := sanitizeFileStem(stem)
	outPNG := filepath.Join(outDir, fmt.Sprintf("%s_p%d_%d.png", safeStem, page, time.Now().UnixNano()))

	pyExe := previewPythonBinary()
	cmd := exec.Command(pyExe, "-c", pdfRenderScript, pdfPath, outPNG, strconv.Itoa(page))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = err.Error()
		}
		return "", 0, fmt.Errorf("pymupdf (%s): %s", pyExe, errText)
	}

	totalPages := 0
	line := strings.TrimSpace(stdout.String())
	if parts := strings.Split(line, "|"); len(parts) >= 2 && parts[0] == "OK" {
		if n, err := strconv.Atoi(parts[1]); err == nil {
			totalPages = n
		}
	}
	if _, err := os.Stat(outPNG); err != nil {
		return "", 0, fmt.Errorf("rendered png missing: %w", err)
	}
	return outPNG, totalPages, nil
}

const pdfRenderAllScript = `
import os
import sys
import fitz

pdf_path = sys.argv[1]
out_dir = sys.argv[2]
prefix = sys.argv[3]
max_pages = int(sys.argv[4])

doc = fitz.open(pdf_path)
total = len(doc)
if total == 0:
    sys.stderr.write("pdf has 0 pages\n")
    sys.exit(2)

count = min(total, max_pages)
paths = []
for idx in range(count):
    page = doc[idx]
    rect = page.rect
    max_dim = max(rect.width, rect.height, 1.0)
    scale = min(2.0, 2200.0 / max_dim)
    pix = page.get_pixmap(matrix=fitz.Matrix(scale, scale), alpha=False)
    out_png = os.path.join(out_dir, f"{prefix}_p{idx + 1}.png")
    pix.save(out_png)
    paths.append(out_png)

print(f"OK|{total}|{len(paths)}")
for p in paths:
    print(p)
`

func renderPDFAllPagesToPNG(pdfPath string, maxPages int) ([]string, int, error) {
	if maxPages < 1 {
		maxPages = maxPreviewPDFPages
	}
	outDir := filepath.Join(os.TempDir(), "deckpilot-preview")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, 0, fmt.Errorf("create temp preview dir: %w", err)
	}
	sweepOldPreviews(outDir, 24*time.Hour)

	stem := strings.TrimSuffix(filepath.Base(pdfPath), filepath.Ext(pdfPath))
	prefix := fmt.Sprintf("%s_%d", sanitizeFileStem(stem), time.Now().UnixNano())

	pyExe := previewPythonBinary()
	cmd := exec.Command(pyExe, "-c", pdfRenderAllScript, pdfPath, outDir, prefix, strconv.Itoa(maxPages))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = err.Error()
		}
		return nil, 0, fmt.Errorf("pymupdf (%s): %s", pyExe, errText)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 2 {
		return nil, 0, fmt.Errorf("pymupdf returned unexpected output: %q", stdout.String())
	}
	header := strings.TrimSpace(lines[0])
	parts := strings.Split(header, "|")
	if len(parts) < 3 || parts[0] != "OK" {
		return nil, 0, fmt.Errorf("pymupdf returned invalid header: %q", header)
	}
	totalPages, _ := strconv.Atoi(parts[1])

	var outPaths []string
	for _, raw := range lines[1:] {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			return nil, 0, fmt.Errorf("rendered png missing: %s (%w)", p, err)
		}
		outPaths = append(outPaths, p)
	}
	if len(outPaths) == 0 {
		return nil, 0, fmt.Errorf("pymupdf produced 0 rendered pages")
	}
	return outPaths, totalPages, nil
}

func sanitizeFileStem(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	if b.Len() == 0 {
		return "doc"
	}
	return b.String()
}

func sweepOldPreviews(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".png") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

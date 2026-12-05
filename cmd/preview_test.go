package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YuujiKamura/deckpilot/pipe"
)

func TestParsePreviewArgs(t *testing.T) {
	opts, err := parsePreviewArgs([]string{"ghostty-123", "--tab", "t_002", "--edge", "bottom", "--size", "420", "--page", "3", "--caption", "図面 p.3", `C:\tmp\a.pdf`})
	if err != nil {
		t.Fatalf("parsePreviewArgs failed: %v", err)
	}
	if opts.session != "ghostty-123" || opts.tab != "id=t_002" || opts.edge != "bottom" || opts.size != "420" || opts.page != 3 || !opts.pageSet || opts.caption != "図面 p.3" || !opts.captionSet || opts.clear {
		t.Fatalf("unexpected opts: %+v", opts)
	}

	// Flags after positional target + defaults (--page omitted => pageSet=false)
	opts2, err := parsePreviewArgs([]string{"ghostty-123", `C:\tmp\a.png`, "--size=600"})
	if err != nil {
		t.Fatalf("parsePreviewArgs trailing flag failed: %v", err)
	}
	if opts2.edge != "right" || opts2.size != "600" || opts2.page != 1 || opts2.pageSet || opts2.tab != "" {
		t.Fatalf("unexpected opts2: %+v", opts2)
	}

	// Clear variant
	opts3, err := parsePreviewArgs([]string{"ghostty-123", "--edge=right", "clear"})
	if err != nil {
		t.Fatalf("parsePreviewArgs clear failed: %v", err)
	}
	if !opts3.clear {
		t.Fatalf("expected clear=true, got %+v", opts3)
	}

	// Reject bad edge, bad page, bad size
	if _, err := parsePreviewArgs([]string{"ghostty-123", "--edge", "top", "clear"}); err == nil {
		t.Fatal("expected error for --edge top")
	}
	if _, err := parsePreviewArgs([]string{"ghostty-123", "--page", "0", `C:\a.pdf`}); err == nil {
		t.Fatal("expected error for --page 0")
	}
	if _, err := parsePreviewArgs([]string{"ghostty-123", "--size", "-5", `C:\a.png`}); err == nil {
		t.Fatal("expected error for --size -5")
	}
}

func TestNormalizeLocalPreviewPath(t *testing.T) {
	got, err := normalizeLocalPreviewPath("/c/work/demo/page_1.png")
	if err != nil {
		t.Fatalf("MSYS path failed: %v", err)
	}
	if !strings.EqualFold(got, `C:\work\demo\page_1.png`) {
		t.Fatalf("got %q, want C:\\work\\demo\\page_1.png", got)
	}

	for _, bad := range []string{
		"http://example.com/a.png",
		"https://example.com/a.png",
		"file:///C:/a.png",
		`\\server\share\a.png`,
		"//server/share/a.png",
	} {
		if _, err := normalizeLocalPreviewPath(bad); err == nil {
			t.Fatalf("expected rejection for %q", bad)
		}
	}
}

func TestPreviewCommandImagePDFAndClear(t *testing.T) {
	tmp := t.TempDir()
	imgFile := filepath.Join(tmp, "drawing.png")
	pdfFile := filepath.Join(tmp, "plan.pdf")
	renderedPNG := filepath.Join(tmp, "plan_p2.png")
	renderedP1 := filepath.Join(tmp, "plan_all_p1.png")
	renderedP2 := filepath.Join(tmp, "plan_all_p2.png")
	for _, f := range []string{imgFile, pdfFile, renderedPNG, renderedP1, renderedP2} {
		if err := os.WriteFile(f, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	origDiscover := previewDiscover
	origActive := previewActiveTab
	origSet := previewSetTabImage
	origClear := previewClearImage
	origRender := previewRenderPDF
	origRenderAll := previewRenderPDFAll
	t.Cleanup(func() {
		previewDiscover = origDiscover
		previewActiveTab = origActive
		previewSetTabImage = origSet
		previewClearImage = origClear
		previewRenderPDF = origRender
		previewRenderPDFAll = origRenderAll
	})

	previewDiscover = func() ([]pipe.Session, error) {
		return []pipe.Session{{Name: "test-sess", PipePath: `\\.\pipe\fake`, PID: 999}}, nil
	}
	previewActiveTab = func(pipePath string) (string, error) { return "1", nil }

	var gotPipe, gotTab, gotEdge, gotSize, gotPath, gotCap string
	previewSetTabImage = func(pipePath, tab, edge, size, imagePath, caption string) (string, error) {
		gotPipe, gotTab, gotEdge, gotSize, gotPath, gotCap = pipePath, tab, edge, size, imagePath, caption
		return "OK|tab_id=t_002|edge=" + edge + "|kind=image", nil
	}
	var cleared bool
	previewClearImage = func(pipePath, tab, edge string) (string, error) {
		cleared = true
		return "OK|tab_id=t_002|edge=" + edge + "|kind=clear", nil
	}
	previewRenderPDF = func(pdfPath string, page int) (string, int, error) {
		if pdfPath != pdfFile || page != 2 {
			t.Fatalf("unexpected pdf render call: %q page=%d", pdfPath, page)
		}
		return renderedPNG, 5, nil
	}
	previewRenderPDFAll = func(pdfPath string, maxPages int) ([]string, int, error) {
		if pdfPath != pdfFile || maxPages != maxPreviewPDFPages {
			t.Fatalf("unexpected pdf all-pages call: %q max=%d", pdfPath, maxPages)
		}
		return []string{renderedP1, renderedP2}, 2, nil
	}

	// 1) Direct image preview (defaults to active tab "1", right, 560, basename caption)
	if err := previewCommand([]string{"test-sess", imgFile}); err != nil {
		t.Fatalf("image preview failed: %v", err)
	}
	if gotPipe != `\\.\pipe\fake` || gotTab != "1" || gotEdge != "right" || gotSize != "560" || gotPath != imgFile || gotCap != "drawing.png" {
		t.Fatalf("unexpected image call: pipe=%q tab=%q edge=%q size=%q path=%q cap=%q", gotPipe, gotTab, gotEdge, gotSize, gotPath, gotCap)
	}

	// 2a) PDF preview with explicit --page 2 (single page)
	if err := previewCommand([]string{"test-sess", "--page", "2", "--edge", "bottom", "--size", "480", pdfFile}); err != nil {
		t.Fatalf("pdf preview failed: %v", err)
	}
	if gotPath != renderedPNG || gotEdge != "bottom" || gotSize != "480" || gotCap != "plan.pdf (p.2/5)" {
		t.Fatalf("unexpected pdf call: path=%q edge=%q size=%q cap=%q", gotPath, gotEdge, gotSize, gotCap)
	}

	// 2b) PDF preview without --page renders all pages joined by '\n'
	if err := previewCommand([]string{"test-sess", pdfFile}); err != nil {
		t.Fatalf("pdf all-pages preview failed: %v", err)
	}
	wantAll := renderedP1 + "\n" + renderedP2
	if gotPath != wantAll || gotEdge != "right" || gotSize != "560" || gotCap != "plan.pdf (2 pages)" {
		t.Fatalf("unexpected pdf all-pages call: path=%q edge=%q size=%q cap=%q", gotPath, gotEdge, gotSize, gotCap)
	}

	// 3) Clear
	if err := previewCommand([]string{"test-sess", "clear"}); err != nil {
		t.Fatalf("clear failed: %v", err)
	}
	if !cleared {
		t.Fatal("expected previewClearImage to be called")
	}

	// 4) Unsupported extension rejected
	txtFile := filepath.Join(tmp, "note.txt")
	_ = os.WriteFile(txtFile, []byte("hi"), 0o644)
	if err := previewCommand([]string{"test-sess", txtFile}); err == nil {
		t.Fatal("expected unsupported extension error")
	}
}

func TestParsePreviewArgsURL(t *testing.T) {
	// Cartesian: flag form x edge x size x caption.
	forms := []func(u string) []string{
		func(u string) []string { return []string{"--url", u} },
		func(u string) []string { return []string{"--url=" + u} },
	}
	edges := []string{"right", "bottom"}
	sizes := []string{"560", "auto", "0"}
	captions := []*string{nil, strPtr(""), strPtr("スライド")}
	const u = "https://docs.google.com/presentation/d/abc/edit#slide=id.p"
	n := 0
	for _, form := range forms {
		for _, edge := range edges {
			for _, size := range sizes {
				for _, cap := range captions {
					args := []string{"sess"}
					args = append(args, form(u)...)
					args = append(args, "--edge", edge, "--size", size)
					if cap != nil {
						args = append(args, "--caption="+*cap)
					}
					opts, err := parsePreviewArgs(args)
					if err != nil {
						t.Fatalf("%v: %v", args, err)
					}
					if !opts.urlSet || opts.url != u || opts.target != u || opts.edge != edge || opts.size != size {
						t.Fatalf("%v: unexpected opts %+v", args, opts)
					}
					if opts.clear != (size == "0") {
						t.Fatalf("%v: clear=%v", args, opts.clear)
					}
					if (cap != nil) != opts.captionSet || (cap != nil && opts.caption != *cap) {
						t.Fatalf("%v: caption %+v", args, opts)
					}
					n++
				}
			}
		}
	}
	if n != len(forms)*len(edges)*len(sizes)*len(captions) {
		t.Fatalf("ran %d cases", n)
	}

	bad := [][]string{
		{"sess", "--url"},
		{"sess", "--url", "file:///C:/a.png"},
		{"sess", "--url", "javascript:alert(1)"},
		{"sess", "--url", "ftp://example.com/"},
		{"sess", "--url", "https://"},
		{"sess", "--url", "https://user@example.com/"},
		{"sess", "--url", "https://example.com/a b"},
		{"sess", "--url", "example.com"},
		{"sess", "--url", "https://example.com/", `C:\a.png`},
		{"sess", "--url", "https://example.com/", "--page", "2"},
	}
	for _, args := range bad {
		if _, err := parsePreviewArgs(args); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestPreviewCommandURL(t *testing.T) {
	origDiscover := previewDiscover
	origActive := previewActiveTab
	origWeb := previewSetTabWeb
	origClear := previewClearImage
	origSet := previewSetTabImage
	t.Cleanup(func() {
		previewDiscover = origDiscover
		previewActiveTab = origActive
		previewSetTabWeb = origWeb
		previewClearImage = origClear
		previewSetTabImage = origSet
	})
	previewDiscover = func() ([]pipe.Session, error) {
		return []pipe.Session{{Name: "test-sess", PipePath: `\\.\pipe\fake`, PID: 999}}, nil
	}
	previewActiveTab = func(pipePath string) (string, error) { return "2", nil }
	previewSetTabImage = func(pipePath, tab, edge, size, imagePath, caption string) (string, error) {
		t.Fatalf("--url must not send SET_TAB_IMAGE")
		return "", nil
	}
	var gotPipe, gotTab, gotEdge, gotSize, gotURL, gotCap string
	webCalls := 0
	previewSetTabWeb = func(pipePath, tab, edge, size, webURL, caption string) (string, error) {
		webCalls++
		gotPipe, gotTab, gotEdge, gotSize, gotURL, gotCap = pipePath, tab, edge, size, webURL, caption
		return "OK|tab_id=t_003|edge=" + edge + "|kind=web", nil
	}
	cleared := 0
	previewClearImage = func(pipePath, tab, edge string) (string, error) {
		cleared++
		return "OK|kind=clear", nil
	}

	if err := previewCommand([]string{"test-sess", "--url", "https://example.com/"}); err != nil {
		t.Fatalf("url preview failed: %v", err)
	}
	if webCalls != 1 || gotPipe != `\\.\pipe\fake` || gotTab != "2" || gotEdge != "right" || gotSize != "560" || gotURL != "https://example.com/" || gotCap != "" {
		t.Fatalf("unexpected web call: %q %q %q %q %q %q", gotPipe, gotTab, gotEdge, gotSize, gotURL, gotCap)
	}

	if err := previewCommand([]string{"test-sess", "--tab", "1", "--edge", "bottom", "--size", "auto", "--caption", "slides", "--url=http://localhost:8080/x"}); err != nil {
		t.Fatalf("url preview 2 failed: %v", err)
	}
	if webCalls != 2 || gotTab != "1" || gotEdge != "bottom" || gotSize != "auto" || gotURL != "http://localhost:8080/x" || gotCap != "slides" {
		t.Fatalf("unexpected web call 2: tab=%q edge=%q size=%q url=%q cap=%q", gotTab, gotEdge, gotSize, gotURL, gotCap)
	}

	// --size 0 with --url clears the slot instead of loading the page.
	if err := previewCommand([]string{"test-sess", "--url", "https://example.com/", "--size", "0"}); err != nil {
		t.Fatalf("url size 0 failed: %v", err)
	}
	if cleared != 1 || webCalls != 2 {
		t.Fatalf("expected clear, got cleared=%d webCalls=%d", cleared, webCalls)
	}

	if err := previewCommand([]string{"test-sess", "--url", "file:///C:/x.png"}); err == nil {
		t.Fatal("expected file: URL to be rejected")
	}
}

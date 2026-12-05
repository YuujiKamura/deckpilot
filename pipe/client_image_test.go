package pipe

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestSetTabImageAndClearWireFormat(t *testing.T) {
	rec := &recorder{}
	path := fakeSession(t, func(req string) string {
		rec.add(req)
		if strings.HasPrefix(req, "SET_TAB_IMAGE|") {
			if strings.Contains(req, "|clear") {
				return "OK|tab_id=t_001|edge=right|kind=clear"
			}
			return "OK|tab_id=t_001|edge=right|kind=image"
		}
		return "ERR|unexpected"
	})

	imgPath := `C:\work\demo\page_1.png`
	caption := "下江津橋 規制図 (p.1)"
	resp, err := SetTabImage(path, "id=t_001", "right", "560", imgPath, caption)
	if err != nil {
		t.Fatalf("SetTabImage failed: %v", err)
	}
	if resp != "OK|tab_id=t_001|edge=right|kind=image" {
		t.Fatalf("unexpected resp: %q", resp)
	}

	reqs := rec.all()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(reqs))
	}
	wantPathB64 := base64.StdEncoding.EncodeToString([]byte(imgPath))
	wantCapB64 := base64.StdEncoding.EncodeToString([]byte(caption))
	want := "SET_TAB_IMAGE|id=t_001|right|560|" + wantPathB64 + "|" + wantCapB64
	if reqs[0] != want {
		t.Fatalf("wire mismatch:\n got: %s\nwant: %s", reqs[0], want)
	}

	// Clear command
	clearResp, err := ClearTabImage(path, "0", "bottom")
	if err != nil {
		t.Fatalf("ClearTabImage failed: %v", err)
	}
	if !strings.HasPrefix(clearResp, "OK|") {
		t.Fatalf("unexpected clearResp: %q", clearResp)
	}
	reqs = rec.all()
	if reqs[1] != "SET_TAB_IMAGE|0|bottom|0|clear" {
		t.Fatalf("clear wire mismatch: %q", reqs[1])
	}
}

func TestSetTabImageRejectsInvalidArgsAndServerErrors(t *testing.T) {
	if _, err := SetTabImage(`\\.\pipe\unused`, "0", "top", "560", `C:\a.png`, ""); err == nil {
		t.Fatal("expected error for invalid edge 'top'")
	}
	if _, err := SetTabImage(`\\.\pipe\unused`, "bad|tab", "right", "560", `C:\a.png`, ""); err == nil {
		t.Fatal("expected error for invalid tab selector")
	}

	path := fakeSession(t, func(req string) string {
		return "ERR|image_not_found"
	})
	if _, err := SetTabImage(path, "0", "right", "560", `C:\missing.png`, ""); err == nil || !strings.Contains(err.Error(), "image_not_found") {
		t.Fatalf("expected server image_not_found error, got %v", err)
	}
}

func TestActiveTabIndexParsesListTabsHeader(t *testing.T) {
	path := fakeSession(t, func(req string) string {
		return "LIST_TABS|3|2\nTAB|0|t_001||\nTAB|1|t_002||\nTAB|2|t_003||"
	})
	idx, err := ActiveTabIndex(path)
	if err != nil {
		t.Fatalf("ActiveTabIndex failed: %v", err)
	}
	if idx != "2" {
		t.Fatalf("ActiveTabIndex = %q, want %q", idx, "2")
	}
}

func TestSetTabLabelWireFormat(t *testing.T) {
	rec := &recorder{}
	path := fakeSession(t, func(req string) string {
		rec.add(req)
		if strings.HasPrefix(req, "SET_TAB_LABEL|") {
			return "OK|tab_id=t_001|label=set"
		}
		return "ERR|unexpected"
	})

	if err := SetTabLabel(path, "id=t_001", "規制図"); err != nil {
		t.Fatalf("SetTabLabel set failed: %v", err)
	}
	if err := SetTabLabel(path, "", ""); err != nil {
		t.Fatalf("SetTabLabel clear failed: %v", err)
	}

	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	wantSet := "SET_TAB_LABEL|id=t_001|" + base64.StdEncoding.EncodeToString([]byte("規制図"))
	if reqs[0] != wantSet {
		t.Fatalf("set wire mismatch:\n got: %s\nwant: %s", reqs[0], wantSet)
	}
	if reqs[1] != "SET_TAB_LABEL|0|clear" {
		t.Fatalf("clear wire mismatch: %q", reqs[1])
	}
}

func TestSetTabWebWireFormat(t *testing.T) {
	rec := &recorder{}
	path := fakeSession(t, func(req string) string {
		rec.add(req)
		if strings.HasPrefix(req, "SET_TAB_WEB|") {
			return "OK|tab_id=t_001|edge=right|kind=web"
		}
		return "ERR|unexpected"
	})

	u := "https://docs.google.com/presentation/d/abc/edit?usp=sharing#slide=id.p"
	resp, err := SetTabWeb(path, "id=t_001", "right", "560", u, "")
	if err != nil {
		t.Fatalf("SetTabWeb failed: %v", err)
	}
	if resp != "OK|tab_id=t_001|edge=right|kind=web" {
		t.Fatalf("unexpected resp: %q", resp)
	}
	if _, err := SetTabWeb(path, "", "bottom", "", "http://example.com", "スライド"); err != nil {
		t.Fatalf("SetTabWeb with caption failed: %v", err)
	}
	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	want0 := "SET_TAB_WEB|id=t_001|right|560|" + base64.StdEncoding.EncodeToString([]byte(u))
	if reqs[0] != want0 {
		t.Fatalf("wire mismatch:\n got: %s\nwant: %s", reqs[0], want0)
	}
	want1 := "SET_TAB_WEB|0|bottom|560|" + base64.StdEncoding.EncodeToString([]byte("http://example.com")) + "|" + base64.StdEncoding.EncodeToString([]byte("スライド"))
	if reqs[1] != want1 {
		t.Fatalf("wire mismatch:\n got: %s\nwant: %s", reqs[1], want1)
	}
}

func TestSetTabWebRejectsInvalidArgsAndServerErrors(t *testing.T) {
	for _, c := range []struct{ tab, edge, size, url string }{
		{"0", "top", "560", "https://example.com"},
		{"bad|tab", "right", "560", "https://example.com"},
		{"0", "right", "5|6", "https://example.com"},
		{"0", "right", "560", "file:///C:/a.png"},
		{"0", "right", "560", "javascript:alert(1)"},
		{"0", "right", "560", ""},
	} {
		if _, err := SetTabWeb(`\\.\pipe\unused`, c.tab, c.edge, c.size, c.url, ""); err == nil {
			t.Fatalf("expected error for %+v", c)
		}
	}
	path := fakeSession(t, func(req string) string { return "ERR|url_scheme_not_allowed" })
	if _, err := SetTabWeb(path, "0", "right", "560", "https://example.com", ""); err == nil || !strings.Contains(err.Error(), "url_scheme_not_allowed") {
		t.Fatalf("expected server error, got %v", err)
	}
}

func TestValidateWebURL(t *testing.T) {
	schemes := []struct {
		s  string
		ok bool
	}{{"http://", true}, {"https://", true}, {"HTTPS://", true}, {"file:///", false}, {"javascript:", false}, {"ftp://", false}, {"", false}, {"//", false}}
	hosts := []struct {
		s  string
		ok bool
	}{{"example.com", true}, {"localhost:8080", true}, {"[::1]", true}, {"", false}, {"user@example.com", false}}
	tails := []struct {
		s  string
		ok bool
	}{{"", true}, {"/a?b=1#c", true}, {"/a b", false}, {"/\"x", false}, {"/日本", false}, {"/a|b", false}}
	n := 0
	for _, s := range schemes {
		for _, h := range hosts {
			for _, tl := range tails {
				u := s.s + h.s + tl.s
				err := ValidateWebURL(u)
				if want := s.ok && h.ok && tl.ok; want != (err == nil) {
					t.Fatalf("ValidateWebURL(%q) err=%v want ok=%v", u, err, want)
				}
				n++
			}
		}
	}
	if n != len(schemes)*len(hosts)*len(tails) {
		t.Fatalf("ran %d", n)
	}
}

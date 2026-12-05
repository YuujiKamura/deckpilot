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

package cmd

import (
	"encoding/json"
	"testing"
)

func TestParseWebArgs(t *testing.T) {
	opts, err := parseWebArgs([]string{"my-session", "--tab", "id=t_004", "--edge", "bottom", "drag", "1", "2", "3", "4"})
	if err != nil || opts.tab != "id=t_004" || opts.edge != "bottom" || opts.action != "drag" || opts.session != "my-session" || len(opts.args) != 4 {
		t.Fatalf("parse = %+v, %v", opts, err)
	}
	for _, args := range [][]string{
		{}, {"session"}, {"session", "--tab", "bad", "shot"}, {"session", "--edge", "top", "shot"},
	} {
		if _, err := parseWebArgs(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestWebMouseCalls(t *testing.T) {
	calls, _, err := webCalls("drag", []string{"10", "20", "30", "40", "--steps", "2"})
	if err != nil || len(calls) != 4 {
		t.Fatalf("drag = %v, %v", calls, err)
	}
	for i, want := range []struct {
		kind    string
		x, y    float64
		buttons float64
	}{
		{"mousePressed", 10, 20, 1},
		{"mouseMoved", 20, 30, 1},
		{"mouseMoved", 30, 40, 1},
		{"mouseReleased", 30, 40, 0},
	} {
		var got map[string]any
		if err := json.Unmarshal(calls[i].params, &got); err != nil {
			t.Fatal(err)
		}
		if calls[i].method != "Input.dispatchMouseEvent" || got["type"] != want.kind || got["button"] != "left" || got["x"] != want.x || got["y"] != want.y || got["buttons"] != want.buttons {
			t.Errorf("drag event %d = %v", i, got)
		}
	}
	calls, _, err = webCalls("click", []string{"10", "20", "--right", "--count", "2"})
	if err != nil || len(calls) != 4 {
		t.Fatalf("click = %v, %v", calls, err)
	}
	var last map[string]any
	if err := json.Unmarshal(calls[3].params, &last); err != nil {
		t.Fatal(err)
	}
	if last["button"] != "right" || last["clickCount"] != float64(2) {
		t.Errorf("second right click release = %v", last)
	}
}

func TestWebCallsRejectMalformedArguments(t *testing.T) {
	for _, args := range [][]string{
		{"shot"}, {"drag", "1", "2", "3", "4", "--steps", "0"}, {"click", "NaN", "2"},
		{"key", "ArrowLeft", "--unknown"}, {"type", "one", "two"}, {"cdp", "Page.getLayoutMetrics", "{"},
	} {
		if _, _, err := webCalls(args[0], args[1:]); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

package cmd

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"image/png"
	"io"
	"math"
	"os"
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/YuujiKamura/deckpilot/pipe"
)

type webOptions struct {
	session, tab, edge, action string
	args                       []string
}

func parseWebArgs(args []string) (webOptions, error) {
	usage := fmt.Errorf("usage: deckpilot web <session> [--tab T] [--edge right|bottom] <shot|drag|click|key|type|cdp> ...")
	if len(args) < 2 || args[0] == "" {
		return webOptions{}, usage
	}
	opts := webOptions{session: args[0]}
	flags := flag.NewFlagSet("web", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&opts.tab, "tab", "", "")
	flags.StringVar(&opts.edge, "edge", "right", "")
	if err := flags.Parse(args[1:]); err != nil {
		return opts, err
	}
	if flags.NArg() == 0 {
		return opts, usage
	}
	if (opts.tab != "" && !pipe.ValidTab(opts.tab)) || (opts.edge != "right" && opts.edge != "bottom") {
		return opts, fmt.Errorf("invalid tab or edge")
	}
	opts.action, opts.args = flags.Arg(0), flags.Args()[1:]
	return opts, nil
}

func Web(args []string) {
	opts, err := parseWebArgs(args)
	if err == nil {
		err = runWeb(opts)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runWeb(opts webOptions) error {
	calls, output, err := webCalls(opts.action, opts.args)
	if err != nil {
		return err
	}
	path, err := resolvePreviewPipe(opts.session)
	if err != nil {
		return err
	}
	if opts.tab == "" {
		opts.tab, _ = previewActiveTab(path)
		if opts.tab == "" {
			opts.tab = "0"
		}
	}
	var result []byte
	for _, call := range calls {
		result, err = pipe.WebCDP(path, opts.tab, opts.edge, call.method, call.params)
		if err != nil {
			return err
		}
	}
	switch opts.action {
	case "shot":
		var shot struct{ Data []byte }
		if err := json.Unmarshal(result, &shot); err != nil {
			return err
		}
		image, err := png.DecodeConfig(bytes.NewReader(shot.Data))
		if err != nil {
			return err
		}
		var metrics struct {
			CSSVisualViewport struct{ ClientWidth, ClientHeight float64 }
		}
		layout, err := pipe.WebCDP(path, opts.tab, opts.edge, "Page.getLayoutMetrics", []byte("{}"))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(layout, &metrics); err != nil {
			return err
		}
		if err := os.WriteFile(output, shot.Data, 0644); err != nil {
			return err
		}
		view := metrics.CSSVisualViewport
		fmt.Printf("%g × %g CSS px (%d × %d PNG px)\n", view.ClientWidth, view.ClientHeight, image.Width, image.Height)
	case "cdp":
		fmt.Println(string(result))
	}
	return nil
}

type webCall struct {
	method string
	params []byte
}

func webCalls(action string, args []string) ([]webCall, string, error) {
	var calls []webCall
	add := func(method string, params map[string]any) {
		data, _ := json.Marshal(params)
		calls = append(calls, webCall{method, data})
	}
	mouse := func(kind, button string, buttons, count int, x, y float64) {
		add("Input.dispatchMouseEvent", map[string]any{
			"type": kind, "button": button, "buttons": buttons, "clickCount": count, "x": x, "y": y,
		})
	}
	switch action {
	case "shot":
		if len(args) == 1 {
			add("Page.captureScreenshot", map[string]any{"format": "png"})
			return calls, args[0], nil
		}
	case "drag", "click":
		coordinateCount := 2
		if action == "drag" {
			coordinateCount = 4
		}
		if len(args) < coordinateCount {
			break
		}
		var xy [4]float64
		for i, arg := range args[:coordinateCount] {
			value, err := strconv.ParseFloat(arg, 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > math.MaxInt32 {
				return nil, "", fmt.Errorf("invalid CSS coordinate %q", arg)
			}
			xy[i] = value
		}
		flags := flag.NewFlagSet(action, flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		var steps, count int
		var right bool
		if action == "drag" {
			flags.IntVar(&steps, "steps", 10, "")
		} else {
			flags.IntVar(&count, "count", 1, "")
			flags.BoolVar(&right, "right", false, "")
		}
		if err := flags.Parse(args[coordinateCount:]); err != nil {
			return nil, "", err
		}
		if flags.NArg() != 0 {
			break
		}
		if action == "drag" {
			if steps < 1 || steps > 1000 {
				return nil, "", fmt.Errorf("steps must be between 1 and 1000")
			}
			mouse("mousePressed", "left", 1, 1, xy[0], xy[1])
			for i := 1; i <= steps; i++ {
				fraction := float64(i) / float64(steps)
				mouse("mouseMoved", "left", 1, 0, xy[0]+(xy[2]-xy[0])*fraction, xy[1]+(xy[3]-xy[1])*fraction)
			}
			mouse("mouseReleased", "left", 0, 1, xy[2], xy[3])
		} else {
			if count < 1 || count > 10 {
				return nil, "", fmt.Errorf("count must be between 1 and 10")
			}
			button, buttons := "left", 1
			if right {
				button, buttons = "right", 2
			}
			for i := 1; i <= count; i++ {
				mouse("mousePressed", button, buttons, i, xy[0], xy[1])
				mouse("mouseReleased", button, 0, i, xy[0], xy[1])
			}
		}
		return calls, "", nil
	case "key":
		if len(args) < 1 || args[0] == "" {
			break
		}
		flags := flag.NewFlagSet(action, flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		ctrl, shift, alt := flags.Bool("ctrl", false, ""), flags.Bool("shift", false, ""), flags.Bool("alt", false, "")
		if err := flags.Parse(args[1:]); err != nil {
			return nil, "", err
		}
		if flags.NArg() != 0 {
			break
		}
		modifiers := 0
		if *ctrl {
			modifiers |= 2
		}
		if *shift {
			modifiers |= 8
		}
		if *alt {
			modifiers |= 1
		}
		key := args[0]
		params := map[string]any{"type": "keyDown", "key": key, "modifiers": modifiers}
		if utf8.RuneCountInString(key) == 1 {
			r, _ := utf8.DecodeRuneInString(key)
			upper := unicode.ToUpper(r)
			if upper >= 'A' && upper <= 'Z' {
				params["code"] = "Key" + string(upper)
				params["windowsVirtualKeyCode"] = upper
			}
			if !*ctrl && !*alt {
				params["text"] = key
			}
		} else if vk, ok := webVirtualKeys[key]; ok {
			params["windowsVirtualKeyCode"] = vk
			params["code"] = key
		}
		add("Input.dispatchKeyEvent", params)
		delete(params, "text")
		params["type"] = "keyUp"
		add("Input.dispatchKeyEvent", params)
		return calls, "", nil
	case "type":
		if len(args) == 1 {
			add("Input.insertText", map[string]any{"text": args[0]})
			return calls, "", nil
		}
	case "cdp":
		if len(args) == 2 && json.Valid([]byte(args[1])) {
			return []webCall{{args[0], []byte(args[1])}}, "", nil
		}
	}
	return nil, "", fmt.Errorf("invalid arguments for web %q", action)
}

var webVirtualKeys = map[string]int{
	"Backspace": 8, "Tab": 9, "Enter": 13, "Escape": 27, "PageUp": 33,
	"PageDown": 34, "End": 35, "Home": 36, "ArrowLeft": 37, "ArrowUp": 38,
	"ArrowRight": 39, "ArrowDown": 40, "Insert": 45, "Delete": 46,
}

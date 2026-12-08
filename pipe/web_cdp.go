package pipe

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	winio "github.com/Microsoft/go-winio"
)

// WebCDP calls a method once and consumes its result. Replaying either
// exchange after a transport error could repeat input or lose a result.
func WebCDP(path, tab, edge, method string, params []byte) ([]byte, error) {
	if !ValidTab(tab) || (edge != "right" && edge != "bottom") {
		return nil, fmt.Errorf("invalid tab or edge")
	}
	if method == "" || strings.ContainsAny(method, "|\r\n") || !json.Valid(params) {
		return nil, fmt.Errorf("invalid CDP method or JSON")
	}
	if base64.StdEncoding.EncodedLen(len(params)) > 60*1024 {
		return nil, fmt.Errorf("CDP parameters exceed the pipe request limit")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	request := fmt.Sprintf("WEB_CDP|%s|%s|%s|%s", tab, edge, method, base64.StdEncoding.EncodeToString(params))
	if len(request)+1 > 65536 {
		return nil, fmt.Errorf("CDP request exceeds the pipe request limit")
	}
	return pollWebCDP(ctx, request, 50*time.Millisecond, func(ctx context.Context, req string) (string, error) {
		return webCDPExchange(ctx, path, req)
	})
}

func webCDPExchange(ctx context.Context, path, request string) (string, error) {
	conn, err := winio.DialPipeContext(ctx, path)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return "", err
		}
	}
	if _, err := io.WriteString(conn, request+"\n"); err != nil {
		return "", err
	}
	// The JSON is base64 encoded and a screenshot may span many pipe reads.
	const maxWire = ((32<<20)+2)/3*4 + 16
	line, err := bufio.NewReader(io.LimitReader(conn, maxWire)).ReadString('\n')
	return strings.TrimRight(line, "\r\n"), err
}

func pollWebCDP(ctx context.Context, request string, interval time.Duration, exchange func(context.Context, string) (string, error)) ([]byte, error) {
	// Rate limiting happens before dispatch. This explicit refusal is safe
	// to retry even when a transport error would leave the outcome unknown.
	requestWithBackoff := func(req string) (string, error) {
		for {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			reply, err := exchange(ctx, req)
			delay, limited := strings.CutPrefix(reply, "ERR|RATE_LIMITED|")
			if err != nil || !limited {
				return reply, err
			}
			ms, err := strconv.ParseUint(delay, 10, 32)
			if err != nil || ms == 0 {
				return "", fmt.Errorf("invalid rate limit response")
			}
			timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
			}
		}
	}
	response, err := requestWithBackoff(request)
	if err != nil {
		return nil, err
	}
	if reason, ok := IsError(response); ok {
		return nil, fmt.Errorf("server: %s", reason)
	}
	job, ok := strings.CutPrefix(response, "OK|job=")
	id, parseErr := strconv.ParseUint(job, 10, 64)
	if !ok || parseErr != nil || id == 0 {
		return nil, fmt.Errorf("invalid WEB_CDP job response")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
		response, err = requestWithBackoff("WEB_CDP_RESULT|" + job)
		if err != nil {
			return nil, err
		}
		if response == "PENDING" {
			continue
		}
		if reason, ok := IsError(response); ok {
			return nil, fmt.Errorf("server: %s", reason)
		}
		result, ok := strings.CutPrefix(response, "OK|")
		if !ok {
			return nil, fmt.Errorf("invalid WEB_CDP_RESULT response")
		}
		return base64.StdEncoding.DecodeString(result)
	}
}
